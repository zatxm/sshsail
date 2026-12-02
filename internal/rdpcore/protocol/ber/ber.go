// Package ber implements the definite-length ASN.1 encoding used by RDP's
// T.125 connection PDUs (ITU-T X.690).
package ber

import (
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
	"strconv"
)

const (
	ClassUniversal   = 0
	ClassApplication = 0x40
	Constructed      = 0x20
	TagOctetString   = 4
)

const maxInt = int(^uint(0) >> 1)

var errEncoding = errors.New("invalid BER encoding")

func WriteTag(w io.Writer, class, form byte, number int) error {
	if number < 0 {
		return errEncoding
	}
	if number < 31 {
		return write(w, []byte{class | form | byte(number)})
	}
	var buf [11]byte
	pos := len(buf) - 1
	buf[pos] = byte(number & 127)
	for number >>= 7; number != 0; number >>= 7 {
		pos--
		buf[pos] = byte(number&127) | 128
	}
	pos--
	buf[pos] = class | form | 31
	return write(w, buf[pos:])
}

func WriteLength(w io.Writer, length int) error {
	if length < 0 {
		return errEncoding
	}
	if length < 128 {
		return write(w, []byte{byte(length)})
	}
	var buf [9]byte
	binary.BigEndian.PutUint64(buf[1:], uint64(length))
	count := (bits.Len(uint(length)) + 7) / 8
	start := len(buf) - count - 1
	buf[start] = byte(count) | 128
	return write(w, buf[start:])
}

func WriteOctetString(w io.Writer, data []byte) error {
	return writeValue(w, TagOctetString, data)
}

func WriteBoolean(w io.Writer, value bool) error {
	var result byte
	if value {
		result = 255
	}
	return write(w, []byte{1, 1, result})
}

func writeValue(w io.Writer, id byte, data []byte) error {
	if err := write(w, []byte{id}); err != nil {
		return err
	}
	if err := WriteLength(w, len(data)); err != nil {
		return err
	}
	return write(w, data)
}

func write(w io.Writer, data []byte) error {
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func readByte(r io.Reader) (byte, error) {
	if b, ok := r.(io.ByteReader); ok {
		return b.ReadByte()
	}
	var data [1]byte
	_, err := io.ReadFull(r, data[:])
	return data[0], err
}

func ReadTag(r io.Reader) (class byte, constructed bool, number int, err error) {
	first, err := readByte(r)
	if err != nil {
		return 0, false, 0, err
	}
	class, constructed = first&0xc0, first&Constructed != 0
	number = int(first & 31)
	if number < 31 {
		return
	}
	number = 0
	for {
		digit, e := readByte(r)
		if e != nil {
			return 0, false, 0, e
		}
		value := int(digit & 127)
		if number > (maxInt-value)/128 || (number == 0 && value == 0) {
			return 0, false, 0, errEncoding
		}
		number = number*128 + value
		if digit&128 == 0 {
			if number < 31 {
				return 0, false, 0, errEncoding
			}
			return
		}
	}
}

func ReadLength(r io.Reader) (int, error) {
	lead, err := readByte(r)
	if err != nil {
		return 0, err
	}
	if lead < 128 {
		return int(lead), nil
	}
	size := int(lead & 127)
	if size == 0 || size > strconv.IntSize/8 {
		return 0, errEncoding
	}
	var raw [8]byte
	if _, err = io.ReadFull(r, raw[8-size:]); err != nil {
		return 0, err
	}
	length := binary.BigEndian.Uint64(raw[:])
	if length > uint64(maxInt) {
		return 0, errEncoding
	}
	return int(length), nil
}

func ReadInteger(r io.Reader) (int, error)    { return readSigned(r, 2) }
func ReadEnumerated(r io.Reader) (int, error) { return readSigned(r, 10) }

func readSigned(r io.Reader, expected int) (int, error) {
	class, constructed, number, err := ReadTag(r)
	if err != nil {
		return 0, err
	}
	if class != ClassUniversal || constructed || number != expected {
		return 0, errEncoding
	}
	n, err := ReadLength(r)
	if err != nil {
		return 0, err
	}
	if n == 0 || n > strconv.IntSize/8 {
		return 0, errEncoding
	}
	var values [8]byte
	data := values[:n]
	if _, err = io.ReadFull(r, data); err != nil {
		return 0, err
	}
	result := int(int8(data[0]))
	for _, b := range data[1:] {
		result = (result << 8) | int(b)
	}
	return result, nil
}

type DomainParameters struct {
	MaxChannelIDs, MaxUserIDs, MaxTokenIDs  int
	NumPriorities, MinThroughput, MaxHeight int
	MaxMCSPDUSize, ProtocolVersion          int
}

func (p *DomainParameters) fields() [8]*int {
	return [8]*int{&p.MaxChannelIDs, &p.MaxUserIDs, &p.MaxTokenIDs, &p.NumPriorities,
		&p.MinThroughput, &p.MaxHeight, &p.MaxMCSPDUSize, &p.ProtocolVersion}
}

func WriteDomainParameters(w io.Writer, p DomainParameters) error {
	var sequence [80]byte
	data := sequence[:0]
	for _, field := range p.fields() {
		value := int64(*field)
		var full [8]byte
		binary.BigEndian.PutUint64(full[:], uint64(value))
		width := len(full)
		for width > 1 && value == value<<8>>8 {
			value <<= 8
			width--
		}
		data = append(data, 2, byte(width))
		data = append(data, full[8-width:]...)
	}
	return writeValue(w, 0x30, data)
}

func ReadDomainParameters(r io.Reader) (DomainParameters, error) {
	var p DomainParameters
	class, constructed, number, err := ReadTag(r)
	if err != nil {
		return p, err
	}
	if class != ClassUniversal || !constructed || number != 16 {
		return p, errEncoding
	}
	size, err := ReadLength(r)
	if err != nil {
		return p, err
	}
	// Eight signed integers, each at most eight bytes, plus BER headers.
	if size < 24 || size > 152 {
		return p, errEncoding
	}
	payload := &io.LimitedReader{R: r, N: int64(size)}
	for _, field := range p.fields() {
		value, err := ReadInteger(payload)
		if err != nil {
			return DomainParameters{}, err
		}
		*field = value
	}
	if payload.N != 0 {
		return DomainParameters{}, errEncoding
	}
	return p, nil
}
