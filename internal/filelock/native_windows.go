package filelock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// Lock byte zero so older SshSail processes and installers see the same lock.
func lockHandle(f *os.File, mode Mode) error {
	var flags uint32
	if mode != Read {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if mode == TryWrite {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	if err == windows.ERROR_LOCK_VIOLATION {
		return ErrBusy
	}
	return err
}

func (l *Lease) Close() error {
	err := windows.UnlockFileEx(windows.Handle(l.file.Fd()), 0, 1, 0, &windows.Overlapped{})
	return errors.Join(err, l.file.Close())
}
