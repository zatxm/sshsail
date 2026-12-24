package termtransfer

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
)

// X/YMODEM have no unique initiation signature. Only arm them for an explicit
// command, never on a lone 'C', NAK or other ordinary screen output.
func (f *Filter) Command(line string) {
	if f == nil || f.Active() || strings.ContainsAny(line, "\r\n;|&<>") {
		return
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return
	}
	name := strings.TrimPrefix(path.Base(fields[0]), "l")
	var r Request
	switch name {
	case "rx", "sx":
		r.Protocol = "XMODEM"
	case "rb", "sb":
		r.Protocol = "YMODEM"
	case "rz", "sz":
	default:
		return
	}
	r.Upload = name[0] == 'r'
	for _, arg := range fields[1:] {
		switch arg {
		case "-h", "--help", "--version", "-V":
			return
		case "-X", "--xmodem":
			r.Protocol = "XMODEM"
		case "-g", "--ymodem":
			r.Protocol = "YMODEM"
		case "-Z", "--zmodem":
			return
		default:
			if !strings.HasPrefix(arg, "-") {
				r.Filename = path.Base(strings.Trim(arg, "'\""))
			}
		}
	}
	if r.Protocol == "" || r.Filename == "" && (!r.Upload || r.Protocol == "XMODEM") {
		return
	}
	if !validName(r.Filename) {
		r.Filename = "xmodem.bin"
	}
	f.start(r, nil)
}

const (
	soh = 1
	stx = 2
	eot = 4
	ack = 6
	nak = 0x15
	can = 0x18
)

var errModem = errors.New("X/YMODEM 传输失败")

type xyWire struct {
	*job
	in    *bufio.Reader
	batch bool
}

func (j *job) xymodem(sel Selection) ([]byte, error) {
	x := xyWire{j, bufio.NewReader(j), j.status.Protocol == "YMODEM"}
	var err error
	if j.status.Upload {
		err = x.upload(sel.Files)
	} else {
		err = x.download(sel.Directory)
	}
	if err != nil {
		j.f.Send(bytes.Repeat([]byte{can}, 8))
		return nil, err
	}
	tail, _ := x.in.Peek(x.in.Buffered())
	return tail, nil
}

func (x *xyWire) wait(allowed string) (byte, error) {
	for range 8192 {
		if err := x.ctx.Err(); err != nil {
			return 0, err
		}
		b, err := x.in.ReadByte()
		if err != nil {
			return 0, err
		}
		if b == can {
			return 0, errModem
		}
		if strings.IndexByte(allowed, b) >= 0 {
			return b, nil
		}
	}
	return 0, errModem
}

func (x *xyWire) send(packet []byte) error {
	for range 10 {
		if _, err := x.Write(packet); err != nil {
			return err
		}
		reply, err := x.wait("\x06\x15")
		if err != nil {
			return err
		}
		if reply == ack {
			return nil
		}
	}
	return errModem
}

func (x *xyWire) block(id byte, data []byte, crc bool) error {
	start := byte(soh)
	if len(data) == 1024 {
		start = stx
	}
	packet := append([]byte{start, id, ^id}, data...)
	if crc {
		packet = binary.BigEndian.AppendUint16(packet, crc16(data))
	} else {
		var sum byte
		for _, b := range data {
			sum += b
		}
		packet = append(packet, sum)
	}
	return x.send(packet)
}

func (x *xyWire) upload(paths []string) error {
	if len(paths) == 0 || !x.batch && len(paths) != 1 {
		return errModem
	}
	for _, file := range paths {
		if err := x.sendFile(file); err != nil {
			return err
		}
		x.status.Completed++
	}
	if !x.batch {
		return nil
	}
	if _, err := x.wait("C"); err != nil {
		return err
	}
	return x.block(0, make([]byte, 128), true)
}
func (x *xyWire) sendFile(file string) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !validName(info.Name()) {
		return errModem
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return errModem
	}
	x.status.Name, x.status.Size, x.status.Bytes = info.Name(), info.Size(), 0
	if x.batch {
		if _, err = x.wait("C"); err != nil {
			return err
		}
		header := fmt.Appendf(nil, "%s\x00%d", info.Name(), info.Size())
		size := 128
		if len(header) >= size {
			size = 1024
		}
		header = append(header, make([]byte, size-len(header))...)
		if err = x.block(0, header, true); err != nil {
			return err
		}
	}
	req, err := x.wait("C\x15")
	if err != nil {
		return err
	}
	for id := byte(1); x.status.Bytes < info.Size(); id++ {
		left := info.Size() - x.status.Bytes
		size := 128
		if x.batch && left > 1024 {
			size = 1024
		}
		buf := bytes.Repeat([]byte{0x1a}, size)
		n := min(int64(size), left)
		if _, err = io.ReadFull(f, buf[:n]); err != nil {
			return err
		}
		if err = x.block(id, buf, req == 'C'); err != nil {
			return err
		}
		x.status.Bytes += n
		x.progress()
	}
	return x.send([]byte{eot})
}

func (x *xyWire) receive(id byte) ([]byte, error) {
	for range 10 {
		b, err := x.wait("\x01\x02\x04")
		if err != nil {
			return nil, err
		}
		if b == eot {
			return nil, io.EOF
		}
		size := 128
		if b == stx {
			size = 1024
		}
		block := make([]byte, size+4)
		if _, err = io.ReadFull(x.in, block); err != nil {
			return nil, err
		}
		if block[0] != ^block[1] || crc16(block[2:]) != 0 {
			if _, err = x.Write([]byte{nak}); err != nil {
				return nil, err
			}
			continue
		}
		if block[0] == id {
			return block[2 : 2+size], nil
		}
		if block[0] != id-1 {
			return nil, errModem
		}
		if _, err = x.Write([]byte{ack}); err != nil {
			return nil, err
		}
	}
	return nil, errModem
}

func (x *xyWire) download(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for range maxEntries {
		name, size := x.status.Filename, int64(-1)
		if x.batch {
			if _, err = x.Write([]byte{'C'}); err != nil {
				return err
			}
			meta, err := x.receive(0)
			if err != nil {
				return err
			}
			prefix, rest, ok := bytes.Cut(meta, []byte{0})
			if !ok {
				return errModem
			}
			if len(prefix) == 0 {
				_, err = x.Write([]byte{ack})
				return err
			}
			name = string(prefix)
			fields := strings.Fields(strings.SplitN(string(rest), "\x00", 2)[0])
			if len(fields) > 0 {
				size, err = strconv.ParseInt(fields[0], 10, 64)
				if err != nil || size < 0 {
					return errModem
				}
			}
			if _, err = x.Write([]byte{ack}); err != nil {
				return err
			}
		}
		if !validName(name) {
			return errModem
		}
		if err = receiveFile(root, name, func(f *os.File) error { return x.recvFile(f, name, size) }); err != nil {
			return err
		}
		x.status.Completed++
		if _, err = x.Write([]byte{ack}); err != nil {
			return err
		}
		if !x.batch {
			return nil
		}
	}
	return errModem
}

func (x *xyWire) recvFile(f *os.File, name string, size int64) error {
	x.status.Name, x.status.Size, x.status.Bytes = name, size, 0
	if _, err := x.Write([]byte{'C'}); err != nil {
		return err
	}
	for id := byte(1); ; id++ {
		data, err := x.receive(id)
		if err == io.EOF {
			if size >= 0 && x.status.Bytes != size {
				return errModem
			}
			return f.Sync()
		}
		if err != nil {
			return err
		}
		if size >= 0 {
			if x.status.Bytes >= size {
				return errModem
			}
			data = data[:min(int64(len(data)), size-x.status.Bytes)]
		}
		if _, err = f.Write(data); err != nil {
			return err
		}
		x.status.Bytes += int64(len(data))
		x.progress()
		if _, err = x.Write([]byte{ack}); err != nil {
			return err
		}
	}
}
