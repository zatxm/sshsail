package scpclient

import (
	"fmt"
	"io"
	"io/fs"
	"time"
)

type Sender struct {
	wire           *wire
	limits         Limits
	recursive      bool
	depth, entries int
	bytes          int64
}

func (c *Client) Upload(directory string, tree bool, write func(*Sender) error) error {
	return c.transfer("-t", directory, tree, func(w *wire) error {
		if err := w.status(); err != nil {
			return err
		}
		out := Sender{wire: w, limits: c.limits, recursive: tree}
		if err := write(&out); err != nil {
			return err
		}
		for out.depth != 0 {
			if err := out.LeaveDir(); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Sender) header(kind byte, name string, mode fs.FileMode, stamp time.Time, size int64) error {
	if err := checkName(name); err != nil {
		return err
	}
	if size < 0 || size > s.limits.MaxFileSize || size > s.limits.MaxTotalSize-s.bytes || s.entries >= s.limits.MaxEntries {
		return ErrTooLarge
	}
	if sec := stamp.Unix(); sec >= 0 && !stamp.IsZero() {
		if err := s.wire.exchange(fmt.Sprintf("T%d 0 %d 0\n", sec, sec)); err != nil {
			return err
		}
	}
	record := fmt.Sprintf("%c%04o %d %s\n", kind, mode.Perm(), size, name)
	if len(record) > 4097 {
		return ErrTooLarge
	}
	if err := s.wire.exchange(record); err != nil {
		return err
	}
	s.entries++
	s.bytes += size
	return nil
}

func (s *Sender) File(name string, mode fs.FileMode, modified time.Time, size int64, data io.Reader) error {
	if err := s.header('C', name, mode, modified, size); err != nil {
		return err
	}
	if err := s.wire.copyBody(s.wire.ch, data, size); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return fmt.Errorf("%w: %s", ErrSourceChanged, name)
		}
		return err
	}
	return s.wire.exchange("\x00")
}

func (s *Sender) EnterDir(name string, mode fs.FileMode, modified time.Time) error {
	if !s.recursive {
		return ErrProtocol
	}
	if s.depth >= s.limits.MaxDepth {
		return ErrTooLarge
	}
	if err := s.header('D', name, mode, modified, 0); err != nil {
		return err
	}
	s.depth++
	return nil
}

func (s *Sender) LeaveDir() error {
	if s.depth == 0 {
		return ErrProtocol
	}
	if err := s.wire.exchange("E\n"); err != nil {
		return err
	}
	s.depth--
	return nil
}
