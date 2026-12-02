package sftpclient

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/pkg/sftp"
)

const (
	MaxEditFileBytes     = 1 << 20
	MaxExternalEditBytes = 32 << 20
	documentBOM          = "\uFEFF"
)

var (
	errEditInPlace          = errors.New("edit through the existing file")
	ErrNotRegularFile       = errors.New("sftp: preview requires a regular file")
	ErrUnsupportedEncoding  = errors.New("sftp: remote file is not UTF-8 text")
	ErrRemoteChanged        = errors.New("sftp: remote file changed since it was opened")
	ErrPreviewFileTooLarge  = errors.New("file exceeds the preview size limit")
	ErrEditFileTooLarge     = errors.New("sftp: remote text file exceeds 1 MiB")
	ErrExternalEditTooLarge = errors.New("sftp: remote file exceeds 32 MiB")
)

type Revision [sha256.Size]byte

type TextDocument struct {
	Text     string
	Revision Revision
	UTF8BOM  bool
}

func editSizeError(limit int) error {
	switch limit {
	case MaxExternalEditBytes:
		return ErrExternalEditTooLarge
	case MaxEditFileBytes:
		return ErrEditFileTooLarge
	default:
		return ErrPreviewFileTooLarge
	}
}

func (w *Worker) openText(r Remote, name string, gen uint64) (TextDocument, error) {
	data, err := w.readFileBytes(r, name, gen, MaxEditFileBytes)
	if err != nil {
		return TextDocument{}, err
	}
	text, bom := bytes.CutPrefix(data, []byte(documentBOM))
	if bytes.IndexByte(text, 0) != -1 || !utf8.Valid(text) {
		return TextDocument{}, ErrUnsupportedEncoding
	}
	return TextDocument{Text: string(text), Revision: sha256.Sum256(data), UTF8BOM: bom}, nil
}

func (w *Worker) saveText(r Remote, name, text string, base Revision, bom bool, gen uint64) (TextDocument, error) {
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return TextDocument{}, ErrUnsupportedEncoding
	}
	prefix := ""
	if bom {
		prefix = documentBOM
	}
	if len(text) > MaxEditFileBytes-len(prefix) {
		return TextDocument{}, ErrEditFileTooLarge
	}
	data := []byte(prefix + text)
	if err := w.replaceDocumentBytes(r, name, data, base, MaxEditFileBytes, gen); err != nil {
		return TextDocument{}, err
	}
	return TextDocument{Text: text, Revision: sha256.Sum256(data), UTF8BOM: bom}, nil
}

// A single sink enforces the same limit for pipelined SFTP and sequential reads.
type documentWriter struct {
	worker         *Worker
	generation     uint64
	dst            io.Writer
	limit, written int
	err            error
}

func (s *documentWriter) Write(p []byte) (int, error) {
	switch {
	case s.worker.canceled(s.generation):
		s.err = ErrCanceled
	case len(p) > s.limit-s.written:
		s.err = editSizeError(s.limit)
	}
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.dst.Write(p)
	s.written += n
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	s.err = err
	return n, err
}

func (w *Worker) streamDocument(src io.Reader, dst io.Writer, limit int, gen uint64) error {
	sink := documentWriter{worker: w, generation: gen, dst: dst, limit: limit}
	if w.canceled(gen) {
		return ErrCanceled
	}
	if fast, ok := src.(io.WriterTo); ok {
		n, err := fast.WriteTo(&sink)
		if sink.err != nil {
			return sink.err
		}
		if err == nil || n != 0 || sink.written != 0 {
			return err
		}
		// Some servers reject the stat used to start a parallel read.
	}
	buf := uploadChunkPool.Get().(*[uploadChunkSize]byte)
	defer uploadChunkPool.Put(buf)
	for {
		if w.canceled(gen) {
			return ErrCanceled
		}
		n, err := src.Read(buf[:])
		if n != 0 {
			if _, writeErr := sink.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
}

func documentInfo(r Remote, name string, limit int) (os.FileInfo, error) {
	if name == "" || limit < 0 {
		return nil, os.ErrInvalid
	}
	stat, ok := r.(remoteLinker)
	if !ok {
		return nil, nil
	}
	f, err := stat.Lstat(name)
	switch {
	case err != nil:
		return nil, err
	case f == nil || !f.Mode().IsRegular():
		if limit == MaxEditFileBytes {
			return nil, ErrUnsupportedEncoding
		}
		return nil, ErrNotRegularFile
	case f.Size() > int64(limit):
		return nil, editSizeError(limit)
	}
	return f, nil
}

func (w *Worker) readDocument(r Remote, name string, gen uint64, limit int, dst io.Writer) (err error) {
	if w.canceled(gen) {
		return ErrCanceled
	}
	if _, err = documentInfo(r, name, limit); err != nil {
		return err
	}
	f, err := r.Open(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return w.streamDocument(f, dst, limit, gen)
}

func (w *Worker) readFileBytes(r Remote, name string, gen uint64, limit int) ([]byte, error) {
	var data bytes.Buffer
	if err := w.readDocument(r, name, gen, limit, &data); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func revisionError(name string, err error, limit int) error {
	if IsPathNotFound(err) || errors.Is(err, ErrNotRegularFile) || errors.Is(err, ErrUnsupportedEncoding) || errors.Is(err, editSizeError(limit)) {
		return fmt.Errorf("%s: %w", name, ErrRemoteChanged)
	}
	return err
}

func (w *Worker) replaceDocumentBytes(r Remote, name string, data []byte, old Revision, limit int, gen uint64) error {
	if IsSCP(r) {
		return ErrSCPNoEdit
	}
	dst, ok := r.(transferRemote)
	if !ok {
		return ErrUnsupported
	}
	if len(data) > limit {
		return editSizeError(limit)
	}
	if w.canceled(gen) {
		return ErrCanceled
	}
	info, err := documentInfo(r, name, limit)
	if err != nil {
		return revisionError(name, err, limit)
	}

	if supportsPosixRename(dst) {
		err = w.stageDocument(dst, name, info, data, old, limit, gen)
		if !errors.Is(err, errEditInPlace) {
			return err
		}
	}
	return w.editThroughHandle(dst, name, data, old, limit, gen)
}

func syncEditedFile(f TransferFile) error {
	err := f.Sync()
	if isUnsupportedSFTP(err) || errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	return err
}

// Verify the current revision immediately before publishing. The checksum
// streams into SHA-256 instead of retaining another copy of the document.
func (w *Worker) stageDocument(r transferRemote, name string, original os.FileInfo, data []byte, old Revision, limit int, gen uint64) error {
	tmp := path.Join(path.Dir(name), ".sshsail-edit-"+rand.Text()+".part")
	f, err := r.OpenTransferFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if errors.Is(err, os.ErrPermission) {
		return errEditInPlace
	}
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = r.Remove(tmp)
		}
	}()
	// When a rename would change the owner or group, keep the existing inode.
	if owner, ok := original.Sys().(*sftp.FileStat); ok && owner != nil {
		var staged os.FileInfo
		staged, err = r.Lstat(tmp)
		if err == nil {
			other, ok := staged.Sys().(*sftp.FileStat)
			if !ok || other == nil || owner.UID != other.UID || owner.GID != other.GID {
				err = errEditInPlace
			}
		}
	}
	if err == nil {
		err = r.Chmod(tmp, original.Mode().Perm())
	}
	if err == nil {
		_, err = w.copy(f, bytes.NewReader(data), gen, 0, 0, 0, 0)
	}
	if err == nil {
		err = syncEditedFile(f)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	digest := sha256.New()
	if err = w.readDocument(r, name, gen, limit, digest); err != nil {
		return revisionError(name, err, limit)
	}
	if !bytes.Equal(digest.Sum(nil), old[:]) {
		return ErrRemoteChanged
	}
	if w.canceled(gen) {
		return ErrCanceled
	}
	err = r.PosixRename(tmp, name)
	published = err == nil
	if errors.Is(err, os.ErrPermission) || isUnsupportedSFTP(err) {
		return errEditInPlace
	}
	return err
}

// A writable file can live in a read-only directory. Use one read/write
// handle so checking the revision and writing refer to the same open file.
func (w *Worker) editThroughHandle(r transferRemote, name string, data []byte, old Revision, limit int, gen uint64) (err error) {
	if _, err = documentInfo(r, name, limit); err != nil {
		return revisionError(name, err, limit)
	}
	f, err := r.OpenTransferFile(name, os.O_RDWR)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	var previous bytes.Buffer
	if err = w.streamDocument(f, &previous, limit, gen); err != nil {
		return revisionError(name, err, limit)
	}
	if sha256.Sum256(previous.Bytes()) != old {
		return ErrRemoteChanged
	}
	if w.canceled(gen) {
		return ErrCanceled
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	originalSize := previous.Len()
	n, err := w.copy(f, bytes.NewReader(data), gen, 0, 0, 0, 0)
	if err == nil && len(data) < previous.Len() {
		err = f.Truncate(int64(len(data)))
	}
	if err == nil {
		err = syncEditedFile(f)
	}
	if err != nil && (n != 0 || len(data) == 0) {
		// If a write fails, restore the prior bytes while the handle is usable.
		_, restoreErr := f.Seek(0, io.SeekStart)
		if restoreErr == nil {
			_, restoreErr = previous.WriteTo(f)
		}
		if restoreErr == nil {
			restoreErr = f.Truncate(int64(originalSize))
		}
		if restoreErr == nil {
			restoreErr = syncEditedFile(f)
		}
		err = errors.Join(err, restoreErr)
	}
	return err
}
