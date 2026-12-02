package rdp

import (
	"encoding/binary"
	"fmt"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mcs"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mppc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/sec"
)

const (
	channelFirst      = 1
	channelLast       = 2
	channelShowHeader = 16
	channelFlow       = 32 | 64
	channelHeader     = 8
	vcChunkSize       = 1600
	maxChannelMessage = 64 << 20
	maxChannelScratch = 256 << 20
)

type channelMessage struct {
	want int
	data []byte
}

func (c *Client) registerChannelHandler(name string, fn func(uint16, []byte)) {
	if c.channelHandlers == nil {
		c.channelHandlers = make(map[string]func(uint16, []byte))
	}
	c.channelHandlers[name] = fn
}

func (c *Client) discardChannelMessage(id uint16) {
	if msg, ok := c.vcReassembly[id]; ok {
		c.vcReassemblyTotal -= cap(msg.data)
		delete(c.vcReassembly, id)
	}
}

// Process CHANNEL_PDU_HEADER after the security layer has verified the packet.
func (c *Client) handleVirtualChannelData(id uint16, wire []byte) {
	if len(wire) < channelHeader {
		return
	}
	handler := c.channelHandlers[c.channelMap[id]]
	if handler == nil {
		return
	}
	total := binary.LittleEndian.Uint32(wire)
	flags := binary.LittleEndian.Uint32(wire[4:])
	if flags&channelFlow != 0 {
		return
	}
	if flags&channelFirst != 0 {
		c.discardChannelMessage(id)
	}
	chunk := wire[channelHeader:]
	if compression := byte(flags >> 16); compression&(mppc.FlagCompressed|mppc.FlagReset|mppc.FlagFlush) != 0 {
		var err error
		chunk, err = c.mppcDecomp.Decompress(chunk, compression)
		if err != nil {
			c.discardChannelMessage(id)
			return
		}
	}
	if total > maxChannelMessage || uint64(len(chunk)) > uint64(total) {
		c.discardChannelMessage(id)
		return
	}

	edge := flags & (channelFirst | channelLast)
	msg, pending := c.vcReassembly[id]
	if edge == channelFirst|channelLast || edge == 0 && !pending {
		if len(chunk) == int(total) {
			handler(id, chunk)
		}
		return
	}
	if edge == channelFirst {
		msg = channelMessage{want: int(total)}
	} else if !pending || msg.want != int(total) || len(chunk) > msg.want-len(msg.data) {
		c.discardChannelMessage(id)
		return
	}
	size := len(msg.data) + len(chunk)
	if flags&channelLast != 0 && size != msg.want {
		c.discardChannelMessage(id)
		return
	}
	if size > cap(msg.data) {
		// A large advertised total is cheap until its data actually arrives.
		old := cap(msg.data)
		capacity := min(msg.want, max(size, old*2))
		if capacity-old > maxChannelScratch-c.vcReassemblyTotal {
			c.discardChannelMessage(id)
			return
		}
		next := make([]byte, len(msg.data), capacity)
		copy(next, msg.data)
		msg.data = next
		c.vcReassemblyTotal += capacity - old
	}
	msg.data = append(msg.data, chunk...)
	if c.vcReassembly == nil {
		c.vcReassembly = make(map[uint16]channelMessage)
	}
	c.vcReassembly[id] = msg
	if flags&channelLast != 0 {
		c.discardChannelMessage(id)
		handler(id, msg.data)
	}
}

func (c *Client) sendChannelData(name string, data []byte) error {
	if uint64(len(data)) > uint64(^uint32(0)) {
		return fmt.Errorf("RDP payload too large for %q", name)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	var channel uint16
	for id, label := range c.channelMap {
		if label == name {
			channel = id
			break
		}
	}
	if channel == 0 {
		return fmt.Errorf("RDP channel %q is unavailable", name)
	}

	var packet [channelHeader + vcChunkSize]byte
	binary.LittleEndian.PutUint32(packet[:], uint32(len(data)))
	var base uint32
	if len(data) > vcChunkSize || c.channelOpts[channel]&mcs.ChannelOptionShowProtocol != 0 {
		base = channelShowHeader
	}
	for off := 0; off < len(data); {
		end := min(off+vcChunkSize, len(data))
		flags := base
		if off == 0 {
			flags |= channelFirst
		}
		if end == len(data) {
			flags |= channelLast
		}
		binary.LittleEndian.PutUint32(packet[4:], flags)
		n := copy(packet[channelHeader:], data[off:end])
		wire := packet[:channelHeader+n]
		if c.crypto != nil {
			wire = c.crypto.Encrypt(wire, sec.Encrypt)
		}
		if err := c.writeMCS(channel, wire); err != nil {
			return err
		}
		off = end
	}
	return nil
}
