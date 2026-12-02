package util

import (
	"encoding/hex"
	"fmt"
	"log/slog"
)

// Keep formatting in LogValue so disabled statements skip it.
type hexInteger struct {
	value  uint32
	digits int
}

func (n hexInteger) LogValue() slog.Value {
	return slog.StringValue(fmt.Sprintf("0x%0*X", n.digits, n.value))
}

func Hex2(name string, n uint8) slog.Attr {
	return slog.Any(name, hexInteger{uint32(n), 2})
}

func Hex4(name string, n uint16) slog.Attr {
	return slog.Any(name, hexInteger{uint32(n), 4})
}

func Hex8(name string, n uint32) slog.Attr {
	return slog.Any(name, hexInteger{n, 8})
}

type byteString []byte

func (b byteString) LogValue() slog.Value {
	return slog.StringValue(hex.EncodeToString(b))
}

func Bytes(name string, b []byte) slog.Attr {
	return slog.Any(name, byteString(b))
}
