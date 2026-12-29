//go:build linux || darwin

package app

import (
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

func shell() (string, error) {
	if sh := os.Getenv("SHELL"); filepath.IsAbs(sh) {
		return sh, nil
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh", nil
	}
	return "/bin/sh", nil
}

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
