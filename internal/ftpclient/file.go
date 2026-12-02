package ftpclient

import (
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/zatxm/sshsail/internal/sftpclient"
)

// The transfer queue stages uploads beside the final file. REST reopens a
// stream at the requested offset when verifying or continuing a partial file.
type file struct {
	client                  *Client
	path                    string
	pos                     int64
	current                 *stream
	writable, empty, closed bool
}

func (c *Client) OpenTransferFile(p string, flags int) (sftpclient.TransferFile, error) {
	if flags&os.O_EXCL != 0 {
		return nil, fs.ErrInvalid
	} // FTP has no exclusive create at a chosen path.
	return &file{client: c, path: p, writable: flags&(os.O_WRONLY|os.O_RDWR) != 0, empty: flags&os.O_TRUNC != 0}, nil
}
func (f *file) start(read bool) error {
	if f.closed {
		return os.ErrClosed
	}
	if !read && !f.writable {
		return fs.ErrPermission
	}
	if f.current != nil {
		if f.current.reading == read {
			return nil
		}
		if e := f.current.Close(); e != nil {
			return e
		}
		f.current = nil
	}
	verb := "STOR"
	if read {
		verb = "RETR"
	}
	d, e := f.client.data(verb, f.path, f.pos)
	if e == nil {
		f.current = d
		if !read {
			f.empty = false
		}
	}
	return e
}
func (f *file) Read(p []byte) (int, error) {
	if e := f.start(true); e != nil {
		return 0, e
	}
	n, e := f.current.Read(p)
	f.pos += int64(n)
	return n, e
}
func (f *file) Write(p []byte) (int, error) {
	if e := f.start(false); e != nil {
		return 0, e
	}
	n, e := f.current.Write(p)
	f.pos += int64(n)
	return n, e
}
func (f *file) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += f.pos
	case io.SeekEnd:
		i, e := f.Stat()
		if e != nil {
			return 0, e
		}
		offset += i.Size()
	case io.SeekStart:
	default:
		return 0, fs.ErrInvalid
	}
	if offset < 0 || f.closed {
		return 0, fs.ErrInvalid
	}
	if offset != f.pos && f.current != nil {
		e := f.current.Close()
		f.current = nil
		if e != nil {
			return 0, e
		}
	}
	f.pos = offset
	return offset, nil
}
func (f *file) Stat() (os.FileInfo, error) { return f.client.Lstat(f.path) }
func (f *file) Sync() error                { return nil } // The final control reply confirms completion on Close.
func (f *file) Truncate(size int64) error  { return errors.ErrUnsupported }
func (f *file) Close() error {
	if f.closed {
		return nil
	}
	if f.empty && f.current == nil {
		if e := f.start(false); e != nil {
			f.closed = true
			return e
		}
	}
	f.closed = true
	if f.current != nil {
		return f.current.Close()
	}
	return nil
}

// OpenUploadStage opens a private staging name after the transfer worker has
// checked it. FTP uses STOR for a new file and REST for a resumed stream.
func (c *Client) OpenUploadStage(name string, resume bool) (sftpclient.TransferFile, error) {
	flags := os.O_RDWR | os.O_CREATE
	if !resume {
		flags |= os.O_TRUNC
	}
	return c.OpenTransferFile(name, flags)
}
