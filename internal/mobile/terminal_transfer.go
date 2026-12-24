package mobile

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/zatxm/sshsail/internal/termsize"
	"github.com/zatxm/sshsail/internal/termtransfer"
)

func (s *session) transferControls() {
	c := s.a.command
	if c.input == nil || s.a.active != s {
		return
	}
	busy := s.transfer.Active()
	c.input.Disabled(busy)
	if busy {
		c.button.SetText("取消")
	} else {
		c.button.SetText("发送")
	}
}

func (s *session) transferStatus(st termtransfer.Status) {
	a := s.a
	if st.Done && s.shell != nil {
		w, h := s.screen.Size()
		s.shell.Resize(termsize.Size{Cols: w, Rows: h, PixelWidth: w * 8, PixelHeight: h * 18})
	}
	if a.active != s || a.locked {
		return
	}
	s.transferControls()
	switch {
	case errors.Is(st.Err, context.Canceled):
		a.info("已取消传输")
	case st.Err != nil:
		a.fail(errors.New("终端文件传输失败，请检查文件、权限和连接"))
	case !st.Done:
		msg := st.Protocol + " · " + st.Name + " · " + size(float64(st.Bytes))
		if st.Size >= 0 {
			msg += " / " + size(float64(st.Size))
		}
		a.info(msg)
	case st.Skipped > 0:
		a.info("传输完成（跳过已有文件）")
	default:
		a.info("")
		a.doc.ShowToast("传输完成")
	}
}

func (s *session) pickTransfer(ctx context.Context, r termtransfer.Request) (termtransfer.Selection, error) {
	a := s.a
	allowed := make(chan bool, 1)
	if !a.Post(func() {
		ok := ctx.Err() == nil && !s.closed && s.reason == "" && a.active == s && !a.locked && !a.background && !a.doc.OverlayOpen()
		if ok {
			s.transferControls()
		}
		allowed <- ok
	}) {
		return termtransfer.Selection{}, context.Canceled
	}
	select {
	case ok := <-allowed:
		if !ok {
			return termtransfer.Selection{}, context.Canceled
		}
	case <-ctx.Done():
		return termtransfer.Selection{}, ctx.Err()
	}
	title, verb := "下载文件", "下载"
	if r.Upload {
		title, verb = "上传文件", "选择文件"
	}
	if err := a.ask(ctx, title, s.h.Name+" · "+r.Protocol, verb); err != nil {
		return termtransfer.Selection{}, context.Canceled
	}
	return a.transferDocuments(ctx, r.Upload)
}

// A content URI may be a pipe. Stage only this transfer in a private directory
// so protocols can seek and validate files before opening the save dialog.
func (a *phone) transferDocuments(ctx context.Context, upload bool) (termtransfer.Selection, error) {
	dir, err := os.MkdirTemp(a.store.dir, ".transfer-")
	if err != nil {
		return termtransfer.Selection{}, err
	}
	sel := termtransfer.Selection{Directory: dir, Finish: func(ok bool) error {
		defer os.RemoveAll(dir)
		if !ok || upload {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return a.saveTransfer(ctx, dir)
	}}
	if !upload {
		return sel, nil
	}
	file, err := a.pick("")
	if err != nil {
		return sel, err
	}
	defer file.Close()
	if !component(file.Name()) {
		return sel, errors.New("文件名无效")
	}
	path := filepath.Join(dir, file.Name())
	target, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return sel, err
	}
	defer target.Close()
	if ctx.Err() != nil {
		return sel, ctx.Err()
	}
	_, err = io.Copy(target, file)
	if err == nil {
		err = target.Sync()
	}
	sel.Files = []string{path}
	return sel, err
}

func (a *phone) saveTransfer(ctx context.Context, dir string) (err error) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return err
	}
	// The system picker grants one document at a time. A ZIP preserves the tree.
	single := len(entries) == 1 && !entries[0].IsDir()
	name := "SshSail.zip"
	if single {
		name = entries[0].Name()
	}
	out, err := a.pick(name)
	if err != nil {
		return err
	}
	defer func() {
		if e := out.Close(); err == nil {
			err = e
		}
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if single {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(out, f)
		return err
	}
	archive := zip.NewWriter(out)
	if err = archive.AddFS(os.DirFS(dir)); err != nil {
		return err
	}
	return archive.Close()
}
