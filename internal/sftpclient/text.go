package sftpclient

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

func (w *Worker) storeReviewedText(r Remote, name, body string, overwrite bool, generation uint64) error {
	if len(body) > MaxEditFileBytes || !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return ErrUnsupportedEncoding
	}
	t, ok := r.(transferRemote)
	if !ok || IsSCP(r) {
		return ErrUnsupported
	}
	info, exists, err := remoteLstat(t, name)
	if err != nil {
		return err
	}
	if exists {
		if !overwrite {
			return ErrExists
		}
		if !info.Mode().IsRegular() {
			return ErrNotRegularFile
		}
		old, err := w.openText(r, name, generation)
		if err != nil {
			return err
		}
		_, err = w.saveText(r, name, body, old.Revision, old.UTF8BOM, generation)
		return err
	}
	// A few SFTP v3 servers implement plain RENAME as an overwriting POSIX
	// rename. Use a no-clobber hard link when offered, otherwise exclusive open.
	linker, canLink := r.(interface {
		Link(string, string) error
		HasExtension(string) (string, bool)
	})
	if canLink {
		_, canLink = linker.HasExtension("hardlink@openssh.com")
	}
	target := name
	if canLink {
		target = path.Join(path.Dir(name), ".sshsail-"+rand.Text()+".tmp")
	}
	if w.canceled(generation) {
		return ErrCanceled
	}
	f, err := t.OpenTransferFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	if canLink {
		defer t.Remove(target)
	}
	n, err := io.WriteString(f, body)
	if n != len(body) && err == nil {
		err = io.ErrShortWrite
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		if !canLink {
			_ = t.Remove(target)
		}
		return err
	}
	if canLink {
		if w.canceled(generation) {
			return ErrCanceled
		}
		return linker.Link(target, name)
	}
	return nil
}

// Reports have no caller-supplied filename. Keep retries idempotent and bound disk usage.
func (w *Worker) storeReport(r Remote, body string, generation uint64) (string, error) {
	if len(body) == 0 || len(body) > 64<<10 || !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return "", ErrUnsupportedEncoding
	}
	t, ok := r.(transferRemote)
	if !ok || IsSCP(r) {
		return "", ErrUnsupported
	}
	home, e := r.Getwd()
	if e != nil {
		return "", e
	}
	if !path.IsAbs(home) {
		return "", errors.New("无效的远程目录")
	}
	dir := path.Join(home, ".sshsail-reports")
	info, exists, e := remoteLstat(t, dir)
	if e != nil {
		return "", e
	}
	if !exists {
		if e = t.Mkdir(dir); e == nil {
			if e = t.Chmod(dir, 0700); e != nil {
				return "", e
			}
		}
		info, e = t.Lstat(dir)
		if e != nil {
			return "", e
		}
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("报告目录必须是私有目录")
	}
	dest := path.Join(dir, fmt.Sprintf("%x.txt", sha256.Sum256([]byte(body))))
	existing := func() (bool, error) {
		entry, exists, e := remoteLstat(t, dest)
		if e != nil || !exists {
			return false, e
		}
		if !entry.Mode().IsRegular() || entry.Size() != int64(len(body)) {
			return false, ErrRemoteChanged
		}
		b, truncated, e := ReadAll(r, dest, len(body))
		if e != nil {
			return false, e
		}
		if truncated || string(b) != body {
			return false, ErrRemoteChanged
		}
		return true, nil
	}
	if same, e := existing(); same || e != nil {
		return dest, e
	}
	list, e := r.ReadDir(dir)
	if e != nil {
		return "", e
	}
	if len(list) >= 100 {
		return "", errors.New("报告目录已满，请先清理旧报告")
	}
	if e := w.storeReviewedText(r, dest, body, false, generation); e != nil {
		if same, _ := existing(); !same {
			return "", e
		}
	}
	return dest, nil
}
