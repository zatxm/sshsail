//go:build linux || darwin

package main

import (
	"golang.org/x/sys/unix"
	"os"
)

func unixTitleState(master *os.File, shellPID int) func() (string, []string) {
	return func() (string, []string) {
		dir := processDirectory(shellPID)
		raw, err := master.SyscallConn()
		if err != nil {
			return dir, nil
		}
		var fg int
		if err := raw.Control(func(fd uintptr) { fg, _ = unix.IoctlGetInt(int(fd), unix.TIOCGPGRP) }); err != nil || fg <= 0 || fg == shellPID {
			return dir, nil
		}
		args, _ := processArgs(fg)
		return dir, args
	}
}
