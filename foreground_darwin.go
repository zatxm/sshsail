package main

import (
	"bytes"
	"encoding/binary"

	"golang.org/x/sys/unix"
)

func processArgs(pid int) ([]string, bool) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err == nil && len(raw) >= 4 {
		count := int(binary.NativeEndian.Uint32(raw))
		// Skip the executable path and alignment padding. Stop at argc so the
		// environment following the last argument never appears in a tab title.
		_, data, found := bytes.Cut(raw[4:], []byte{0})
		data = bytes.TrimLeft(data, "\x00")
		if found && count > 0 && count <= len(data) && count <= 4096 {
			args := make([]string, 0, count)
			for len(args) < count {
				arg, rest, ok := bytes.Cut(data, []byte{0})
				if !ok {
					break
				}
				args, data = append(args, string(arg)), rest
			}
			if len(args) == count {
				return args, true
			}
		}
	}

	proc, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return nil, false
	}
	name := unix.ByteSliceToString(proc.Proc.P_comm[:])
	if name == "" {
		return nil, false
	}
	return []string{name}, true
}
