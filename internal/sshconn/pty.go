package sshconn

import (
	"encoding/binary"
	"errors"

	"github.com/zatxm/sshsail/internal/termsize"
	"golang.org/x/crypto/ssh"
)

// SSH transmits cell dimensions first, followed by the measured pixel area
// (RFC 4254 sections 6.2 and 6.7).
func ptyDimensions(size termsize.Size) [16]byte {
	var packet [16]byte
	binary.BigEndian.PutUint32(packet[:4], uint32(max(size.Cols, 1)))
	binary.BigEndian.PutUint32(packet[4:8], uint32(max(size.Rows, 1)))
	binary.BigEndian.PutUint32(packet[8:12], uint32(max(size.PixelWidth, 0)))
	binary.BigEndian.PutUint32(packet[12:], uint32(max(size.PixelHeight, 0)))
	return packet
}

func requestPty(session *ssh.Session, term string, size termsize.Size) error {
	payload := make([]byte, 0, len(term)+45)
	payload = binary.BigEndian.AppendUint32(payload, uint32(len(term)))
	payload = append(payload, term...)
	dimensions := ptyDimensions(size)
	payload = append(payload, dimensions[:]...)
	payload = binary.BigEndian.AppendUint32(payload, 21)
	for _, mode := range [...]struct {
		opcode byte
		value  uint32
	}{
		{ssh.VERASE, 0x7f}, {ssh.ECHO, 1}, {ssh.TTY_OP_ISPEED, 38400}, {ssh.TTY_OP_OSPEED, 38400},
	} {
		payload = append(payload, mode.opcode)
		payload = binary.BigEndian.AppendUint32(payload, mode.value)
	}
	accepted, err := session.SendRequest("pty-req", true, append(payload, 0))
	if err == nil && !accepted {
		return errors.New("ssh: pty request declined")
	}
	return err
}

func windowChange(session *ssh.Session, size termsize.Size) error {
	dimensions := ptyDimensions(size)
	_, err := session.SendRequest("window-change", false, dimensions[:])
	return err
}
