package rdp

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/caps"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/lic"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mcs"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mppc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pdu"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/sec"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/tpkt"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/x224"
)

func (c *Client) securityExchange() (err error) {
	c.clientRandom = [32]byte{}
	if c.selectedProtocol != x224.ProtocolRDP {
		return nil
	}
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrSecurityExchangeFailed, err)
		}
	}()
	if c.serverSec == nil {
		return errors.New("server sent no security block")
	}
	blob, err := sec.DecodeServerSecurityBlob(c.serverSec.RawData)
	if err != nil {
		return err
	}
	rand.Read(c.clientRandom[:])
	packet, err := sec.EncryptRandom(blob.PublicKey, c.clientRandom[:])
	if err != nil {
		return err
	}
	keys, err := sec.NewRDPCrypto(c.clientRandom[:], blob.ServerRandom, c.serverSec.EncryptionMethod)
	if err != nil {
		return err
	}
	if err := c.writeMCS(c.ioChannelID, sec.EncodeSecurityExchange(packet)); err != nil {
		return err
	}
	c.crypto = keys
	return nil
}

func (c *Client) sendClientInfo() error {
	if err := c.credentials(); err != nil {
		return err
	}
	o := c.opts
	info := sec.ClientInfo{Domain: o.Domain, Username: o.Username, Password: o.Password,
		NoAudioPlayback: o.Sound == nil, AutoReconnectCookie: c.arcCookie}
	for _, flag := range [...]struct {
		on   bool
		mask uint32
	}{
		{!o.Wallpaper, sec.PerfDisableWallpaper},
		{!o.FullWindowDrag, sec.PerfDisableFullWindowDrag},
		{!o.MenuAnimations, sec.PerfDisableMenuAnimations},
		{!o.Theming, sec.PerfDisableTheming},
		{!o.CursorShadow, sec.PerfDisableCursorShadow},
		{!o.CursorSettings, sec.PerfDisableCursorSettings},
		{o.FontSmoothing, sec.PerfEnableFontSmoothing},
		{o.DesktopComposition, sec.PerfEnableDesktopComposit},
		{o.Sound == nil, sec.PerfDisablePlaybackSounds},
	} {
		if flag.on {
			info.PerfFlags |= flag.mask
		}
	}
	body, err := sec.EncodeClientInfo(&info)
	if err != nil {
		return err
	}
	if c.crypto == nil {
		body = append(sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{Flags: sec.InfoPkt}), body...)
	} else {
		body = c.crypto.Encrypt(body, sec.InfoPkt|sec.Encrypt)
	}
	return c.writeMCS(c.ioChannelID, body)
}

func (c *Client) writeMCS(channel uint16, data []byte) error {
	frame, err := mcs.EncodeSendDataRequest(c.userChannelID, channel, data)
	if err != nil {
		return err
	}
	return c.tpktConn.Write(x224.EncodeDataTPDU(frame))
}

func (c *Client) readDecryptedPDU() (uint16, []byte, error) {
	for {
		class, action, packet, err := c.tpktConn.ReadPacket()
		if err != nil {
			return 0, nil, err
		}
		if class == tpkt.PacketFastPath {
			if err := c.handleFastPathPDU(action, packet); err != nil {
				return 0, nil, err
			}
			continue
		}
		message, err := x224.DecodeDataTPDU(packet)
		if err != nil {
			return 0, nil, err
		}
		if mcs.PDUType(message) == mcs.DomainMCSPDUDisconnectProviderUltimatum {
			return 0, nil, c.providerDisconnect(message)
		}
		id, data, err := mcs.DecodeSendDataIndication(c.logMcs, message)
		if err != nil {
			return 0, nil, err
		}
		if id == c.messageChannelID && id != 0 {
			if err = c.handleMessageChannel(data); err != nil {
				return 0, nil, err
			}
			continue
		}
		data, redirect := c.decryptSlowPath(data)
		if data == nil {
			return 0, nil, errors.New("RDP packet decryption failed")
		}
		if err = c.autodetect.received(len(data)); err != nil {
			return 0, nil, err
		}
		if id == c.ioChannelID {
			var address []byte
			enhanced := !redirect && len(data) >= 6 && binary.LittleEndian.Uint16(data[2:])&15 == pdu.TypeEnhancedRedirect&15
			if enhanced {
				address = data[6:]
			} else if redirect {
				address = data
			}
			if address != nil {
				if err := c.parseRedirect(address, enhanced); err != nil {
					return 0, nil, err
				}
				continue
			}
		}
		return id, data, nil
	}
}

func (c *Client) providerDisconnect(data []byte) error {
	reason, _ := mcs.DecodeDisconnectProviderUltimatum(c.logMcs, data)
	return fmt.Errorf("%w: MCS provider closed the connection (%d)", ErrDisconnected, reason)
}

func (c *Client) readLicense() (byte, []byte, error) {
	channel, packet, err := c.readLicensingDataPDU()
	if err != nil {
		return 0, nil, err
	}
	header, body, err := sec.DecodeBasicSecurityHeader(packet)
	if err != nil {
		return 0, nil, err
	}
	if channel != c.ioChannelID || header.Flags&sec.LicensePkt == 0 {
		return 0, nil, errors.New("unexpected RDP licensing packet")
	}
	if header.Flags&sec.Encrypt != 0 && c.crypto != nil {
		body, err = c.crypto.Decrypt(body, header.Flags)
		if err != nil {
			return 0, nil, err
		}
	}
	license, data, err := lic.DecodePreamble(body)
	return license.MsgType, data, err
}

func (c *Client) handleLicensing() (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrLicensingFailed, err)
		}
	}()
	var challenge func([]byte) ([]byte, error)
	for step := 0; step < 3; step++ {
		kind, body, err := c.readLicense()
		if err != nil {
			return err
		}
		var response []byte
		switch {
		case kind == lic.ErrorAlert:
			alert, err := lic.DecodeErrorAlert(body)
			if err != nil {
				return err
			}
			if alert.ErrorCode == lic.StatusValidClient {
				return nil
			}
			return fmt.Errorf("server licensing error %#x (transition %#x)", alert.ErrorCode, alert.StateTransition)
		case kind == lic.LicenseRequest && step == 0:
			challenge, response, err = c.startLicense(body)
		case kind == lic.PlatformChallenge && step == 1 && challenge != nil:
			response, err = challenge(body)
		case (kind == lic.NewLicense || kind == lic.UpgradeLicense) && step == 2:
			return nil
		default:
			return fmt.Errorf("unexpected licensing message %#x at step %d", kind, step+1)
		}
		if err != nil {
			return err
		}
		header := sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{Flags: sec.LicensePkt})
		if err := c.writeMCS(c.ioChannelID, append(header, response...)); err != nil {
			return err
		}
	}
	return errors.New("licensing exchange did not complete")
}

func (c *Client) startLicense(body []byte) (func([]byte) ([]byte, error), []byte, error) {
	request, err := lic.DecodeLicenseRequest(body)
	if err != nil {
		return nil, nil, err
	}
	key, err := sec.DecodeServerCertificate(request.ServerCert)
	if err != nil {
		return nil, nil, err
	}
	var random [32]byte
	var secret [48]byte
	rand.Read(random[:])
	rand.Read(secret[:])
	keys, err := lic.DeriveLicenseKeys(secret[:], random[:], request.ServerRandom)
	if err != nil {
		return nil, nil, err
	}
	cipher, err := sec.EncryptRandom(key, secret[:])
	if err != nil {
		return nil, nil, err
	}
	name := c.opts.Host[:min(len(c.opts.Host), 15)]
	reply, err := lic.EncodeNewLicenseRequest(random[:], cipher, c.opts.Username, name)
	return keys.ChallengeReply, reply, err
}

func (c *Client) nextDesktopPDU() (pdu.ShareControlHeader, []byte, error) {
	for {
		id, packet, err := c.readDecryptedPDU()
		if err != nil {
			return pdu.ShareControlHeader{}, nil, err
		}
		if id == c.ioChannelID {
			return pdu.DecodeShareControlHeader(packet)
		}
		c.handleVirtualChannelData(id, packet)
	}
}

func (c *Client) handleCapabilitiesExchange() (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrCapabilitiesFailed, err)
		}
	}()
	header, body, err := c.nextDesktopPDU()
	if err != nil {
		return err
	}
	if header.PDUType != pdu.TypeDemandActive {
		return fmt.Errorf("expected Demand Active, got %#x", header.PDUType)
	}
	demand, err := pdu.DecodeDemandActive(body)
	if err != nil {
		return err
	}
	c.shareID.Store(demand.ShareID)
	c.serverCaps = 0
	sets, _ := caps.DecodeCapabilitySets(c.logPdu, demand.CapabilitySets, demand.NumberCapabilities)
	for _, entry := range sets {
		if entry.Type < 32 {
			c.serverCaps |= 1 << entry.Type
		}
		if entry.Type == caps.TypeBitmap && len(entry.Payload) >= 2 {
			switch depth := binary.LittleEndian.Uint16(entry.Payload); depth {
			case 8, 15, 16, 24, 32:
				c.serverBpp = int(depth)
			}
		}
	}
	c.displayMu.Lock()
	o := c.opts
	data, count := caps.BuildConfirmCapabilities(o.Width, o.Height, o.Depth, o.GFX, c.serverCaps, false)
	c.displayMu.Unlock()
	active, err := pdu.EncodeConfirmActive(c.userChannelID, c.shareID.Load(), "MSTSC\x00", count, data)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.crypto != nil {
		active = c.crypto.Encrypt(active, sec.Encrypt)
	}
	return c.writeMCS(c.ioChannelID, active)
}

func (c *Client) sendDataPDU(kind byte, body []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.userChannelID < 1001 || c.tpktConn == nil {
		return ErrNotConnected
	}
	securityBytes := 0
	if c.crypto != nil {
		securityBytes = 12
	}
	n := securityBytes + pdu.ShareDataOverhead + len(body)
	if n > 16383 {
		return errors.New("RDP Share Data PDU exceeds the MCS length limit")
	}
	header := 14
	if n >= 128 {
		header++
	}
	buf := resizeBitmapBuffer(c.sendBuf, header+n)
	c.sendBuf = buf
	buf[0], buf[1] = tpkt.Version, 0
	binary.BigEndian.PutUint16(buf[2:], uint16(len(buf)))
	buf[4], buf[5], buf[6] = 2, 0xf0, 0x80
	buf[7], buf[12] = mcs.DomainMCSPDUSendDataRequest, 0x70
	binary.BigEndian.PutUint16(buf[8:], c.userChannelID-1001)
	binary.BigEndian.PutUint16(buf[10:], c.ioChannelID)
	if header == 14 {
		buf[13] = byte(n)
	} else {
		binary.BigEndian.PutUint16(buf[13:], uint16(n)|0x8000)
	}
	share := buf[header+securityBytes:]
	pdu.PutShareDataHeader(share, kind, c.userChannelID, c.shareID.Load())
	copy(share[pdu.ShareDataOverhead:], body)
	if c.crypto != nil {
		c.crypto.EncryptInPlace(buf[header:], sec.Encrypt)
	}
	return c.tpktConn.WriteDirect(buf)
}

func (c *Client) handleFinalization() (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrFinalizationFailed, err)
		}
	}()
	if err := c.sendDataPDU(pdu.PDUType2Synchronize, pdu.EncodeSynchronize(c.userChannelID)); err != nil {
		return err
	}
	for _, action := range [...]uint16{pdu.ControlCooperate, pdu.ControlRequestControl} {
		if err := c.sendDataPDU(pdu.PDUType2Control, pdu.EncodeControl(action)); err != nil {
			return err
		}
	}
	if err := c.expectActivation(pdu.PDUType2Synchronize, pdu.PDUType2Control); err != nil {
		return err
	}
	c.sendInputSynchronize()
	if err := c.sendDataPDU(pdu.PDUType2FontList, pdu.EncodeFontList()); err != nil {
		return err
	}
	return c.expectActivation(pdu.PDUType2FontMap, pdu.PDUType2FontMap)
}

func (c *Client) expectActivation(first, second uint8) error {
	gotFirst, gotSecond := false, false
	for range 10 {
		_, data, err := c.nextDesktopPDU()
		if err != nil {
			return err
		}
		header, body, err := pdu.DecodeShareDataHeader(data)
		if err != nil {
			return err
		}
		if header.CompressedType&(mppc.FlagCompressed|mppc.FlagReset|mppc.FlagFlush) != 0 && header.CompressedType&15 <= mppc.TypeRDP5 {
			if decoded, err := c.mppcDecomp.Decompress(body, header.CompressedType); err == nil {
				body = decoded
			}
		}
		kind := header.PDUType2
		if kind == pdu.PDUType2SetErrorInfo && len(body) >= 4 {
			if code := binary.LittleEndian.Uint32(body); code != 0 {
				return fmt.Errorf("server error %#x (%s)", code, pdu.ErrorInfoName(code))
			}
		}
		gotFirst, gotSecond = gotFirst || kind == first, gotSecond || kind == second
		if gotFirst && gotSecond {
			return nil
		}
	}
	return fmt.Errorf("server did not finish activation (%d, %d)", first, second)
}
