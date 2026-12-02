package sftpclient

import (
	"bufio"
	"bytes"
	"io"
	"strconv"
)

type IDNames struct {
	Users, Groups map[uint32]string
}

const maxIDFileBytes = 1 << 20

func readIDFile(remote Remote, name string) map[uint32]string {
	stream, err := remote.Open(name)
	if err != nil {
		return nil
	}
	defer stream.Close()
	return parseIDFile(io.LimitReader(stream, maxIDFileBytes))
}

// Both account formats put the ID in the third field. Use slices of the
// scanner buffer, copying only the names retained in the lookup table.
func parseIDFile(r io.Reader) map[uint32]string {
	names := make(map[uint32]string)
	lines := bufio.NewScanner(r)
	for lines.Scan() && len(names) < 100_000 {
		name, tail, ok := bytes.Cut(lines.Bytes(), []byte(":"))
		if !ok || len(name) == 0 || bytes.IndexByte([]byte("+-#"), name[0]) >= 0 {
			continue
		}
		_, tail, ok = bytes.Cut(tail, []byte(":"))
		if !ok {
			continue
		}
		field, _, _ := bytes.Cut(tail, []byte(":"))
		n, err := strconv.ParseUint(string(field), 10, 32)
		if err == nil && names[uint32(n)] == "" {
			names[uint32(n)] = string(name)
		}
	}
	return names
}
