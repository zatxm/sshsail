package rfb

import (
	"bufio"
	"crypto/des"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	authNone byte = 1
	authVNC  byte = 2
	authRA2  byte = 5
	authARD  byte = 30
)

func Connect(conn net.Conn, cfg Config) (*Client, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 20 * time.Second
	}
	c := &Client{conn: conn, r: bufio.NewReaderSize(conn, 64<<10), timeout: cfg.Timeout, active: true}
	c.networkDeadline()
	defer conn.SetDeadline(time.Time{})
	if err := c.negotiate(cfg); err != nil {
		return nil, err
	}
	var share byte = 1
	if cfg.Exclusive {
		share = 0
	}
	if err := c.write([]byte{share}); err != nil {
		return nil, err
	}
	var init [24]byte
	if _, err := io.ReadFull(c.r, init[:]); err != nil {
		return nil, fmt.Errorf("rfb: server initialization: %w", err)
	}
	var err error
	c.bounds, err = desktopBounds(int(binary.BigEndian.Uint16(init[:2])), int(binary.BigEndian.Uint16(init[2:4])))
	if err != nil {
		return nil, err
	}
	c.Name, err = c.serverString(binary.BigEndian.Uint32(init[20:]))
	if err != nil {
		return nil, err
	}
	if err := c.SetQuality(cfg.PixelFormat, cfg.Encodings); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Client) negotiate(cfg Config) error {
	var banner [12]byte
	if _, err := io.ReadFull(c.r, banner[:]); err != nil {
		return fmt.Errorf("rfb: reading version: %w", err)
	}
	if string(banner[:4]) != "RFB " || banner[7] != '.' || banner[11] != '\n' {
		return ErrProtocol
	}
	var major, minor int
	for i, b := range banner[4:11] {
		if i == 3 {
			continue
		}
		if b < '0' || b > '9' {
			return ErrProtocol
		}
		if i < 3 {
			major = major*10 + int(b-'0')
		} else {
			minor = minor*10 + int(b-'0')
		}
	}
	switch {
	case major == 5 && minor == 0, major == 3 && minor >= 8:
		c.Version = 8
	case major == 3 && minor == 7:
		c.Version = 7
	case major == 3:
		c.Version = 3
	default:
		return fmt.Errorf("%w: RFB %d.%d", ErrUnsupported, major, minor)
	}
	greeting := []byte("RFB 003.003\n")
	greeting[10] = byte(c.Version) + '0'
	if err := c.write(greeting); err != nil {
		return err
	}
	kind, err := c.selectAuth(cfg)
	if err != nil {
		return err
	}
	c.Security = int(kind)
	switch kind {
	case authNone:
		if c.Version < 8 {
			return nil
		}
	case authVNC:
		if err := c.challenge(cfg); err != nil {
			return err
		}
	case authARD:
		if err := c.appleLogin(cfg); err != nil {
			return err
		}
	case authRA2:
		if err := c.rsaAESLogin(cfg); err != nil {
			return err
		}
	}
	return c.securityResult()
}

func (c *Client) selectAuth(cfg Config) (byte, error) {
	if c.Version == 3 {
		value, err := readU32(c.r)
		if err != nil {
			return 0, err
		}
		switch value {
		case 0:
			return 0, c.refusal()
		case uint32(authNone), uint32(authVNC):
			return byte(value), nil
		default:
			return 0, fmt.Errorf("%w: security type %d", ErrUnsupported, value)
		}
	}
	count, err := c.r.ReadByte()
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, c.refusal()
	}
	var options [255]byte
	offered := options[:count]
	if _, err := io.ReadFull(c.r, offered); err != nil {
		return 0, err
	}
	kind := chooseSecurity(offered, cfg.Password != "" || cfg.AskPassword != nil, cfg.Username != "" || cfg.AskCredentials != nil)
	if kind == 0 {
		return 0, fmt.Errorf("%w: security types %v", ErrUnsupported, offered)
	}
	return kind, c.write([]byte{kind})
}

func chooseSecurity(offered []byte, havePassword, haveAccount bool) byte {
	order := []byte{authRA2}
	if haveAccount {
		order = append(order, authARD)
	}
	if havePassword {
		order = append(order, authVNC)
	}
	order = append(order, authNone, authVNC, authARD)
	for _, kind := range order {
		if slices.Contains(offered, kind) {
			return kind
		}
	}
	return 0
}

func (c *Client) networkDeadline() { _ = c.conn.SetDeadline(time.Now().Add(c.timeout)) }
func (c *Client) userWait(callback func() error) error {
	_ = c.conn.SetDeadline(time.Time{})
	defer c.networkDeadline()
	return callback()
}
func (c *Client) credentials(cfg Config, account bool) (string, string, error) {
	name, password := cfg.Username, cfg.Password
	var err error
	if account && cfg.AskCredentials != nil {
		err = c.userWait(func() error { name, password, err = cfg.AskCredentials(); return err })
	} else if password == "" && cfg.AskPassword != nil && (!account || name != "") {
		err = c.userWait(func() error { password, err = cfg.AskPassword(); return err })
	}
	if err == nil && password == "" {
		err = ErrAuthRequired
	}
	if !account {
		name = ""
	}
	return name, password, err
}

func vncResponse(challenge [16]byte, password string) [16]byte {
	var key [8]byte
	copy(key[:], password)
	for i, b := range key {
		key[i] = bits.Reverse8(b)
	}
	block, _ := des.NewCipher(key[:])
	block.Encrypt(challenge[:8], challenge[:8])
	block.Encrypt(challenge[8:], challenge[8:])
	return challenge
}
func (c *Client) challenge(cfg Config) error {
	if cfg.Password == "" && cfg.AskPassword == nil {
		return ErrAuthRequired
	}
	var in [16]byte
	if _, err := io.ReadFull(c.r, in[:]); err != nil {
		return err
	}
	_, password, err := c.credentials(cfg, false)
	if err != nil {
		return err
	}
	out := vncResponse(in, password)
	return c.write(out[:])
}

func readU32(r io.Reader) (uint32, error) {
	var b [4]byte
	_, err := io.ReadFull(r, b[:])
	return binary.BigEndian.Uint32(b[:]), err
}
func (c *Client) serverString(length uint32) (string, error) {
	if length > 4096 {
		return "", fmt.Errorf("%w: server string length %d", ErrProtocol, length)
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(c.r, data); err != nil {
		return "", err
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, string(data)), nil
}
func (c *Client) refusal() error {
	length, err := readU32(c.r)
	if err != nil {
		return err
	}
	reason, err := c.serverString(length)
	if err != nil {
		return err
	}
	return &ServerError{Reason: reason}
}
func (c *Client) securityResult() error {
	result, err := readU32(c.r)
	if err != nil || result == 0 {
		return err
	}
	if c.Version < 8 {
		return ErrAuthFailed
	}
	err = c.refusal()
	var refusal *ServerError
	if errors.As(err, &refusal) {
		return fmt.Errorf("%w: %s", ErrAuthFailed, refusal.Reason)
	}
	return err
}
