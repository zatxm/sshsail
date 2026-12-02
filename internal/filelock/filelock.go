// Package filelock coordinates independent SshSail processes through stable lock files.
package filelock

import (
	"context"
	"errors"
	"os"
	"time"
)

type Mode uint8

const (
	Write Mode = iota
	Read
	TryWrite
)

var ErrBusy = errors.New("file lock is held")

type Lease struct{ file *os.File }

func Acquire(path string, mode Mode) (*Lease, error) {
	return acquire(context.Background(), path, mode, false)
}

// WriteContext lets a cancelled SSH login stop waiting for the OTP counter.
func WriteContext(ctx context.Context, path string) (*Lease, error) {
	return acquire(ctx, path, TryWrite, true)
}

func acquire(ctx context.Context, path string, mode Mode, retry bool) (*Lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = lockHandle(f, mode)
		if err == nil {
			return &Lease{file: f}, nil
		}
		if !retry || !errors.Is(err, ErrBusy) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
		if err = ctx.Err(); err != nil {
			break
		}
	}
	_ = f.Close()
	return nil, err
}
