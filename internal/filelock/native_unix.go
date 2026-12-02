//go:build linux || darwin

package filelock

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockHandle(f *os.File, mode Mode) error {
	op := unix.LOCK_EX
	switch mode {
	case Read:
		op = unix.LOCK_SH
	case TryWrite:
		op |= unix.LOCK_NB
	}
	for {
		err := unix.Flock(int(f.Fd()), op)
		switch err {
		case unix.EINTR:
			continue
		case unix.EWOULDBLOCK:
			return ErrBusy
		default:
			return err
		}
	}
}

// flock is tied to the open file description. Leave the file in place so all
// contenders continue to lock the same inode.
func (l *Lease) Close() error { return l.file.Close() }
