package termtransfer

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/md5" // The trzsz wire protocol requires this checksum.
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Negotiate the line-oriented protocol. It needs no second connection, local
// executable, clipboard access, or permission to read server-specified paths.
func action(ok bool) []byte {
	return frame("ACT", fmt.Appendf(nil, `{"lang":"go","version":"1.0.0","confirm":%t,"protocol":1,"newline":"\n","binary":false,"support_dir":true}`, ok))
}

var encoders = sync.Pool{New: func() any {
	w, _ := zlib.NewWriterLevel(io.Discard, zlib.BestSpeed)
	return w
}}

func frame(kind string, data []byte) []byte {
	var b bytes.Buffer
	b.WriteString("#" + kind + ":")
	enc := base64.NewEncoder(base64.StdEncoding, &b)
	w := encoders.Get().(*zlib.Writer)
	w.Reset(enc)
	w.Write(data)
	w.Close()
	w.Reset(io.Discard)
	encoders.Put(w)
	enc.Close()
	b.WriteByte('\n')
	return b.Bytes()
}

var errFrame = errors.New("trzsz 传输数据无效")

type trzWire struct {
	*job
	in *bufio.Reader
}

func (w *trzWire) read(kind string, limit int) ([]byte, error) {
	if err := w.ctx.Err(); err != nil {
		return nil, err
	}
	prefix, err := w.in.ReadSlice(':')
	if err != nil {
		return nil, err
	}
	if string(prefix) != "#"+kind+":" {
		return nil, errFrame
	}
	var b []byte
	for {
		chunk, err := w.in.ReadSlice('\n')
		if len(b)+len(chunk) > limit*2+1024 {
			return nil, errFrame
		}
		if err != nil && err != bufio.ErrBufferFull {
			return nil, err
		}
		if len(b) == 0 && err == nil {
			return bytes.TrimRight(chunk, "\r\n"), nil
		}
		b = append(b, chunk...)
		if err == nil {
			return bytes.TrimRight(b, "\r\n"), nil
		}
	}
}

func (w *trzWire) receive(kind string, limit int) ([]byte, error) {
	raw, err := w.read(kind, limit)
	if err != nil {
		return nil, err
	}
	r, err := zlib.NewReader(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(raw)))
	if err != nil {
		return nil, errFrame
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, errFrame
	}
	return data, nil
}

func (w *trzWire) number(kind string, n int64) error {
	_, err := w.Write(fmt.Appendf(nil, "#%s:%d\n", kind, n))
	return err
}
func (w *trzWire) expect(n int64) error {
	b, err := w.read("SUCC", 24)
	if err != nil {
		return err
	}
	if string(b) != strconv.FormatInt(n, 10) {
		return errFrame
	}
	return nil
}
func (w *trzWire) count(kind string, max int64) (int64, error) {
	b, err := w.read(kind, 24)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil || n < 0 || n > max {
		return 0, errFrame
	}
	return n, w.number("SUCC", n)
}

func (j *job) trzsz(sel Selection) ([]byte, error) {
	w := trzWire{j, bufio.NewReaderSize(j, 32<<10)}
	if _, err := w.Write(action(true)); err != nil {
		return nil, err
	}
	if err := w.transfer(sel); err != nil {
		w.Write(frame("fail", []byte("Transfer stopped")))
		return nil, err
	}
	_, err := w.Write(frame("EXIT", []byte("Transfer complete")))
	tail, _ := w.in.Peek(w.in.Buffered())
	return tail, err
}

type entry struct {
	PathID int      `json:"path_id"`
	Parts  []string `json:"path_name"`
	Dir    bool     `json:"is_dir"`
}

const maxEntries = 10000

func (w *trzWire) transfer(sel Selection) error {
	raw, err := w.receive("CFG", 65536)
	if err != nil {
		return err
	}
	var cfg struct {
		Protocol          int
		Directory, Binary bool
		ClientFiles       []string `json:"client_files"`
	}
	if json.Unmarshal(raw, &cfg) != nil || cfg.Protocol > 1 || cfg.Binary || len(cfg.ClientFiles) != 0 {
		return errFrame
	}
	if w.status.Upload {
		if cfg.Directory != w.status.Directory {
			return errFrame
		}
		return w.upload(sel.Files)
	}
	root, err := os.OpenRoot(sel.Directory)
	if err != nil {
		return err
	}
	defer root.Close()
	n, err := w.count("NUM", maxEntries)
	if err != nil {
		return err
	}
	dirs := map[string]bool{".": true}
	for range n {
		name, err := w.receive("NAME", 16384)
		if err != nil {
			return err
		}
		var e entry
		if !cfg.Directory {
			e.Parts = []string{string(name)}
		} else if json.Unmarshal(name, &e) != nil {
			return errFrame
		}
		if len(e.Parts) == 0 || len(e.Parts) > 128 {
			return errFrame
		}
		for _, part := range e.Parts {
			if !validName(part) {
				return errors.New("文件名无效")
			}
		}
		path := filepath.Join(e.Parts...)
		if !dirs[filepath.Dir(path)] {
			return errFrame
		}
		if e.Dir {
			if err := root.Mkdir(path, 0700); err != nil {
				return err
			}
			dirs[path] = true
		}
		if _, err = w.Write(frame("SUCC", []byte(e.Parts[0]))); err != nil {
			return err
		}
		if !e.Dir {
			if err = receiveFile(root, path, func(f *os.File) error { return w.save(f, path) }); err != nil {
				return err
			}
			w.status.Completed++
		}
	}
	return nil
}

func validName(s string) bool {
	return s != "" && s != "." && s != ".." && len(s) <= 255 && utf8.ValidString(s) && filepath.IsLocal(s) && strings.IndexFunc(s, unicode.IsControl) < 0 && !strings.ContainsAny(s, "/\\:") && strings.TrimRight(s, ". ") == s
}

func receiveFile(root *os.Root, path string, write func(*os.File) error) (err error) {
	f, err := root.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			root.Remove(path)
		}
	}()
	return write(f)
}

func (w *trzWire) save(f *os.File, path string) error {
	size, err := w.count("SIZE", 1<<50)
	if err != nil {
		return err
	}
	w.status.Name, w.status.Size, w.status.Bytes = filepath.Base(path), size, 0
	hash := md5.New()
	for w.status.Bytes < size {
		data, err := w.receive("DATA", int(min(size-w.status.Bytes, 10<<20)))
		if err != nil {
			return err
		}
		if len(data) == 0 {
			return errFrame
		}
		if _, err = f.Write(data); err != nil {
			return err
		}
		hash.Write(data)
		w.status.Bytes += int64(len(data))
		w.progress()
		if err = w.number("SUCC", int64(len(data))); err != nil {
			return err
		}
	}
	checksum, err := w.receive("MD5", md5.Size)
	if err != nil {
		return err
	}
	if !bytes.Equal(checksum, hash.Sum(nil)) {
		return errors.New("文件校验失败")
	}
	if err = f.Sync(); err != nil {
		return err
	}
	_, err = w.Write(frame("SUCC", checksum))
	return err
}

func (w *trzWire) upload(paths []string) error {
	var list []entry
	for i, path := range paths {
		if !filepath.IsAbs(path) || !validName(filepath.Base(path)) {
			return errors.New("文件名无效")
		}
		err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err = w.ctx.Err(); err != nil {
				return err
			}
			if len(list) >= maxEntries || !validName(d.Name()) || (!d.IsDir() && !d.Type().IsRegular()) || d.IsDir() && !w.status.Directory {
				return errors.New("请选择普通文件或目录，不支持符号链接")
			}
			rel, err := filepath.Rel(filepath.Dir(path), p)
			if err != nil {
				return err
			}
			list = append(list, entry{i, strings.Split(filepath.ToSlash(rel), "/"), d.IsDir()})
			return nil
		})
		if err != nil {
			return err
		}
	}
	n := int64(len(list))
	if err := w.number("NUM", n); err != nil {
		return err
	}
	if err := w.expect(n); err != nil {
		return err
	}
	for _, e := range list {
		name := []byte(e.Parts[0])
		if w.status.Directory {
			name, _ = json.Marshal(e)
		}
		if _, err := w.Write(frame("NAME", name)); err != nil {
			return err
		}
		if _, err := w.receive("SUCC", 16384); err != nil {
			return err
		}
		if !e.Dir {
			if err := w.sendFile(paths[e.PathID], e.Parts); err != nil {
				return err
			}
			w.status.Completed++
		}
	}
	return nil
}

func (w *trzWire) sendFile(path string, parts []string) error {
	var f *os.File
	var err error
	if len(parts) == 1 {
		f, err = os.Open(path)
	} else {
		f, err = os.OpenInRoot(path, filepath.Join(parts[1:]...))
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("请选择普通文件")
	}
	size := info.Size()
	if err = w.number("SIZE", size); err != nil {
		return err
	}
	if err = w.expect(size); err != nil {
		return err
	}
	w.status.Name, w.status.Size, w.status.Bytes = info.Name(), size, 0
	hash := md5.New()
	buf := make([]byte, min(size, 128<<10))
	for w.status.Bytes < size {
		data := buf[:min(int64(len(buf)), size-w.status.Bytes)]
		if _, err = io.ReadFull(f, data); err != nil {
			return err
		}
		hash.Write(data)
		if _, err = w.Write(frame("DATA", data)); err != nil {
			return err
		}
		if err = w.expect(int64(len(data))); err != nil {
			return err
		}
		w.status.Bytes += int64(len(data))
		w.progress()
	}
	digest := hash.Sum(nil)
	if _, err = w.Write(frame("MD5", digest)); err != nil {
		return err
	}
	ack, err := w.receive("SUCC", md5.Size)
	if err != nil {
		return err
	}
	if !bytes.Equal(ack, digest) {
		return errors.New("文件校验失败")
	}
	return nil
}
