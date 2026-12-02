// Package sftpclient operates the file panel and its transfer queue.
package sftpclient

import (
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/pkg/sftp"
)

// Remote is the minimum needed for browsing, previews and simple downloads.
type Remote interface {
	io.Closer
	Getwd() (string, error)
	ReadDir(string) ([]fs.FileInfo, error)
	Open(string) (io.ReadCloser, error)
}

type TransferFile interface {
	io.ReadWriteCloser
	io.Seeker
	Stat() (fs.FileInfo, error)
	Truncate(int64) error
	Sync() error
}

type transferRemote interface {
	Remote
	remoteLinker
	remoteDirectoryCreator
	remoteRenamer
	remoteFileRemover
	remoteChmod
	PosixRename(string, string) error
	OpenTransferFile(string, int) (TransferFile, error)
}

type remoteLinker interface {
	Lstat(string) (fs.FileInfo, error)
}
type remoteCreator interface {
	Create(string) (io.WriteCloser, error)
}
type remoteDirectoryCreator interface{ Mkdir(string) error }
type remoteRenamer interface{ Rename(string, string) error }
type remoteFileRemover interface{ Remove(string) error }
type remoteDirectoryRemover interface{ RemoveDirectory(string) error }
type remoteChmod interface {
	Chmod(string, fs.FileMode) error
}
type remoteChown interface {
	Chown(string, uint32, uint32) error
}
type remoteLinks interface {
	Stat(string) (fs.FileInfo, error)
	ReadLink(string) (string, error)
	Symlink(string, string) error
}

// Keep pkg/sftp's native file handle, including its ordered reads and writes.
type remote struct{ *sftp.Client }

func FromClient(c *sftp.Client) Remote { return remote{Client: c} }
func (r remote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	f, err := r.OpenFile(name, flags)
	if err != nil {
		return nil, err
	}
	return f, nil
}
func (r remote) Open(name string) (io.ReadCloser, error) {
	return r.OpenTransferFile(name, os.O_RDONLY)
}
func (r remote) Create(name string) (io.WriteCloser, error) {
	return r.OpenTransferFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY)
}
func (r remote) CreateFile(name string) error {
	f, err := r.OpenTransferFile(name, os.O_EXCL|os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return err
	}
	return f.Close()
}
func (r remote) Chown(name string, user, group uint32) error {
	return r.Client.Chown(name, int(user), int(group))
}

func isUnsupportedSFTP(err error) bool {
	var status *sftp.StatusError
	return errors.Is(err, sftp.ErrSSHFxOpUnsupported) || (errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxOpUnsupported)
}
