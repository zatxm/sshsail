package sftpclient

import (
	"errors"

	"golang.org/x/sys/unix"
)

func publishNew(source, dest string) error {
	err := unix.Renameat2(unix.AT_FDCWD, source, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) {
		return publishLink(source, dest)
	}
	return err
}
