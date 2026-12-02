package scpclient

import (
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"time"
)

type Stats struct {
	Files int
	Bytes int64
}

type Handler interface {
	Dir(relative string, mode fs.FileMode, modified time.Time) error
	File(relative string, mode fs.FileMode, modified time.Time, size int64) (FileWriter, error)
}

type FileWriter interface {
	io.Writer
	Commit() error
	Abort()
}

type fileHeader struct {
	name string
	mode fs.FileMode
	size int64
}

func readHeader(line string) (fileHeader, error) {
	mode, rest, ok := strings.Cut(line, " ")
	size, name, hasName := strings.Cut(rest, " ")
	if !ok || !hasName || len(mode) < 3 || len(mode) > 4 {
		return fileHeader{}, ErrProtocol
	}
	bits, err := strconv.ParseUint(mode, 8, 12)
	if err != nil {
		return fileHeader{}, ErrProtocol
	}
	length, err := strconv.ParseUint(size, 10, 63)
	if err != nil {
		return fileHeader{}, ErrProtocol
	}
	if err := checkName(name); err != nil {
		return fileHeader{}, err
	}
	return fileHeader{name: name, mode: fs.FileMode(bits).Perm(), size: int64(length)}, nil
}

func readTimes(line string) (time.Time, error) {
	fields := strings.Fields(line)
	if len(fields) != 4 {
		return time.Time{}, ErrProtocol
	}
	var times [4]int64
	for i, field := range fields {
		v, err := strconv.ParseUint(field, 10, 41)
		if err != nil || v > 1<<40 || (i%2 == 1 && v >= 1000000) {
			return time.Time{}, ErrProtocol
		}
		times[i] = int64(v)
	}
	return time.Unix(times[0], times[1]*1000), nil
}

type download struct {
	*wire
	to      Handler
	limits  Limits
	tree    bool
	entries int
	stats   Stats
}

func (c *Client) Download(name string, tree bool, to Handler) (Stats, error) {
	d := download{to: to, limits: c.limits, tree: tree}
	err := c.transfer("-f", name, tree, func(w *wire) error {
		d.wire = w
		return d.directory("", 0)
	})
	return d.stats, err
}

// The outer stream contains exactly the one requested root. Nested streams end
// at their matching E record. Only the caller chooses the root's local name.
func (d *download) directory(parent string, depth int) error {
	var stamp time.Time
	rootSeen := false
	for {
		if err := d.send("\x00"); err != nil {
			return err
		}
		line, err := d.line()
		if err == io.EOF {
			if depth > 0 {
				return io.ErrUnexpectedEOF
			}
			if rootSeen && stamp.IsZero() {
				return nil
			}
			return fmt.Errorf("%w: missing source entry", ErrProtocol)
		}
		if err != nil {
			return err
		}
		if line == "" {
			return ErrProtocol
		}
		switch kind := line[0]; kind {
		case 1, 2:
			return remoteMessage(line[1:], kind == 2)
		case 'E':
			if line != "E" || depth == 0 || !stamp.IsZero() {
				return ErrProtocol
			}
			return nil
		case 'T':
			if !stamp.IsZero() {
				return ErrProtocol
			}
			stamp, err = readTimes(line[1:])
			if err != nil {
				return err
			}
		case 'C', 'D':
			if depth == 0 && rootSeen {
				return ErrProtocol
			}
			header, err := readHeader(line[1:])
			if err != nil {
				return err
			}
			if d.entries >= d.limits.MaxEntries {
				return ErrTooLarge
			}
			d.entries++
			rel := "."
			if depth != 0 {
				rel = path.Join(parent, header.name)
			}
			if kind == 'C' {
				err = d.file(rel, header, stamp)
			} else {
				if !d.tree || header.size != 0 {
					return ErrProtocol
				}
				if depth >= d.limits.MaxDepth {
					return ErrTooLarge
				}
				if err = d.to.Dir(rel, header.mode|fs.ModeDir, stamp); err == nil {
					err = d.directory(rel, depth+1)
				}
			}
			if err != nil {
				return err
			}
			stamp = time.Time{}
			rootSeen = true
		default:
			return remoteMessage(line, true)
		}
	}
}

func (d *download) file(relative string, h fileHeader, stamp time.Time) error {
	if h.size > d.limits.MaxFileSize || h.size > d.limits.MaxTotalSize-d.stats.Bytes {
		return ErrTooLarge
	}
	dst, err := d.to.File(relative, h.mode, stamp, h.size)
	if err != nil {
		return err
	}
	if err = d.send("\x00"); err == nil {
		err = d.copyBody(dst, d.input, h.size)
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
	}
	if err == nil {
		err = d.status()
	}
	if err != nil {
		dst.Abort()
		return err
	}
	if err = dst.Commit(); err != nil {
		return err
	}
	d.stats.Files++
	d.stats.Bytes += h.size
	return nil
}
