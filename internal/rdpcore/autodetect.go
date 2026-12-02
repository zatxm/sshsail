package rdp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/sec"
)

// MS-RDPBCGR 2.2.14. These are the requests used on the main TCP stream.
const (
	rttMeasure          = 0x0001
	rttMeasureOnConnect = 0x1001
	bandwidthStart      = 0x0014
	bandwidthStartSetup = 0x1014
	bandwidthPayload    = 0x0002
	bandwidthStop       = 0x0429
	bandwidthStopSetup  = 0x002b
	networkResultRTT    = 0x0840
	networkResultBW     = 0x0880
	networkResultFull   = 0x08c0
	bandwidthReply      = 0x000b
	bandwidthReplySetup = 0x0003
)

var errNetworkRequest = errors.New("rdp network detection: invalid request")

type networkAutodetect struct {
	window   bandwidthMeasurement // Owned by the receive loop and licensing handshake.
	sampleMu sync.RWMutex
	average  time.Duration
	measured time.Time
}

type bandwidthMeasurement struct {
	since time.Time
	count uint32
	wire  bool
}

func (m *bandwidthMeasurement) include(n int) {
	m.count = uint32(min(uint64(math.MaxUint32), uint64(m.count)+uint64(n)))
}

// received is also called for ordinary PDUs, before decompression.
func (probe *networkAutodetect) received(size int) error {
	m := &probe.window
	if !m.since.IsZero() && m.wire {
		if size < 0 {
			return errNetworkRequest
		}
		m.include(size)
	}
	return nil
}

func (c *Client) NetworkRTT() (time.Duration, time.Time) {
	probe := &c.autodetect
	probe.sampleMu.RLock()
	defer probe.sampleMu.RUnlock()
	return probe.average, probe.measured
}

func (c *Client) OnNetworkRTTChanged(fn func()) {
	c.cbMu.Lock()
	c.onNetworkRTT = fn
	c.cbMu.Unlock()
}

func (c *Client) readLicensingDataPDU() (uint16, []byte, error) {
	for {
		channel, data, err := c.readDataPDU()
		if err != nil || c.messageChannelID == 0 || c.messageChannelID != channel {
			return channel, data, err
		}
		if err = c.handleMessageChannel(data); err != nil {
			return 0, nil, err
		}
	}
}

func (c *Client) handleMessageChannel(data []byte) error {
	header, payload, err := sec.DecodeBasicSecurityHeader(data)
	if err != nil {
		return fmt.Errorf("rdp network detection header: %w", err)
	}
	if header.Flags&sec.AutodetectReq == 0 {
		return fmt.Errorf("rdp network detection: unexpected flags %#x", header.Flags)
	}
	if header.Flags&sec.Encrypt != 0 {
		if c.crypto == nil {
			return errors.New("rdp network detection: missing security context")
		}
		payload, err = c.crypto.Decrypt(payload, header.Flags)
		if err != nil {
			return fmt.Errorf("rdp network detection decrypt: %w", err)
		}
	}
	if err := c.autodetect.received(len(payload)); err != nil {
		return err
	}
	response, updated, err := c.autodetect.handle(payload, time.Now())
	if err != nil {
		return err
	}
	if updated {
		c.cbMu.RLock()
		notify := c.onNetworkRTT
		c.cbMu.RUnlock()
		if notify != nil {
			notify()
		}
	}
	if response.size == 0 {
		return nil
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	reply := response.wire[:response.size]
	if c.crypto != nil {
		reply = c.crypto.Encrypt(reply, sec.AutodetectRsp|sec.Encrypt)
	} else {
		header := sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{Flags: sec.AutodetectRsp})
		reply = append(header, reply...)
	}
	return c.writeMCS(c.messageChannelID, reply)
}

type detectionReply struct {
	wire [14]byte
	size int
}

func newDetectionReply(request []byte, kind uint16, size int) detectionReply {
	result := detectionReply{size: size}
	result.wire[0], result.wire[1] = byte(size), 1
	copy(result.wire[2:4], request[2:4])
	binary.LittleEndian.PutUint16(result.wire[4:], kind)
	return result
}

func (probe *networkAutodetect) handle(packet []byte, now time.Time) (detectionReply, bool, error) {
	var empty detectionReply
	if len(packet) < 6 || packet[1] != 0 {
		return empty, false, errNetworkRequest
	}
	kind := binary.LittleEndian.Uint16(packet[4:])
	length := 6
	switch kind {
	case bandwidthPayload, bandwidthStopSetup:
		length = 8
	case networkResultRTT, networkResultBW:
		length = 14
	case networkResultFull:
		length = 18
	}
	if int(packet[0]) != length || len(packet) < length || length != 8 && len(packet) != length {
		return empty, false, errNetworkRequest
	}
	measurement := &probe.window
	if length == 8 {
		body := int(binary.LittleEndian.Uint16(packet[6:]))
		if measurement.since.IsZero() || measurement.wire || body == 0 || len(packet) != length+body {
			return empty, false, errNetworkRequest
		}
		measurement.include(length + body)
	}

	switch kind {
	case rttMeasure, rttMeasureOnConnect:
		return newDetectionReply(packet, 0, 6), false, nil
	case bandwidthStart, bandwidthStartSetup:
		*measurement = bandwidthMeasurement{since: now, wire: kind == bandwidthStart}
	case bandwidthPayload:
	case bandwidthStop, bandwidthStopSetup:
		if measurement.since.IsZero() || measurement.wire != (kind == bandwidthStop) {
			return empty, false, errNetworkRequest
		}
		elapsed := now.Sub(measurement.since).Milliseconds()
		if elapsed < 0 || elapsed > math.MaxUint32 {
			return empty, false, errNetworkRequest
		}
		replyKind := uint16(bandwidthReplySetup)
		if measurement.wire {
			replyKind = bandwidthReply
		}
		result := newDetectionReply(packet, replyKind, 14)
		binary.LittleEndian.PutUint32(result.wire[6:10], uint32(elapsed))
		binary.LittleEndian.PutUint32(result.wire[10:14], measurement.count)
		*measurement = bandwidthMeasurement{}
		return result, false, nil
	case networkResultRTT, networkResultBW, networkResultFull:
		reading := binary.LittleEndian.Uint32(packet[len(packet)-4:])
		probe.sampleMu.Lock()
		probe.average, probe.measured = time.Duration(reading)*time.Millisecond, now
		probe.sampleMu.Unlock()
		return empty, true, nil
	default:
		return empty, false, fmt.Errorf("rdp network detection: unsupported request 0x%04x", kind)
	}
	return empty, false, nil
}
