package app

import (
	"context"
	"errors"
	"os"

	"github.com/ncruces/zenity"
	"github.com/zatxm/sshsail/internal/termtransfer"
)

func (t *terminalTab) attachLink(link terminalLink) {
	t.link = link
	// Mosh sends screen updates rather than a byte stream.
	if p := t.tab.profile; p != nil && p.Protocol == "Mosh" {
		return
	}
	t.transfer = &termtransfer.Filter{
		Send: link.send, Print: t.decodeRemote, Post: t.a.app.Post,
		Choose: t.pickTransfer, Notify: t.transferStatus,
	}
}

func (t *terminalTab) pickTransfer(ctx context.Context, r termtransfer.Request) (termtransfer.Selection, error) {
	a := t.a
	result := make(chan termtransfer.Selection, 1)
	if !a.app.Post(func() {
		if ctx.Err() != nil || !t.active() || a.isLocked() || a.doc.OverlayOpen() {
			close(result)
			return
		}
		t.hideCompletion()
		a.refreshActions()
		title, action := "选择下载目录", "下载"
		if r.Upload {
			title, action = "上传文件", "上传"
			if r.Directory {
				title = "上传文件夹"
			}
		}
		var opts []zenity.Option
		if !r.Upload || r.Directory {
			opts = append(opts, zenity.Directory())
		}
		home, _ := os.UserHomeDir()
		multi := r.Upload && r.Protocol != "XMODEM"
		a.pickFiles(ctx, a.tr(title)+" · "+r.Protocol+" · "+t.tab.title, a.tr(action), home, false, multi, func(names []string) {
			if !t.active() || !t.transfer.Active() {
				close(result)
				return
			}
			if r.Upload {
				result <- termtransfer.Selection{Files: names}
			} else {
				result <- termtransfer.Selection{Directory: names[0]}
			}
		}, func(string) { close(result) }, opts...)
	}) {
		return termtransfer.Selection{}, context.Canceled
	}
	select {
	case sel, ok := <-result:
		if ok {
			return sel, nil
		}
	case <-ctx.Done():
	}
	return termtransfer.Selection{}, context.Canceled
}

func (t *terminalTab) transferStatus(s termtransfer.Status) {
	a := t.a
	if s.Done && t.link != nil {
		t.link.resize(t.screen.Size())
	}
	if !t.active() || a.isLocked() {
		return
	}
	if s.Done {
		a.refreshActions()
	}
	label := s.Protocol + " · "
	switch {
	case errors.Is(s.Err, context.Canceled):
		a.notice(label + a.tr("已取消传输"))
	case errors.Is(s.Err, os.ErrExist):
		a.noticeError(label + a.tr("目录中已有同名文件"))
	case s.Err != nil:
		a.noticeError(label + a.tr("终端文件传输失败，请检查文件、权限和连接"))
	case s.Done && s.Skipped > 0:
		a.noticeSuccess(label + a.tr("传输完成（跳过已有文件）"))
	case s.Done:
		a.noticeSuccess(label + a.tr("传输完成"))
	default:
		if s.Name != "" {
			label += s.Name + " · " + sizeText(s.Bytes)
			if s.Size >= 0 {
				label += " / " + sizeText(s.Size)
			}
			label += " · "
		}
		a.notice(label + a.tr("按 Ctrl+C 取消"))
	}
}
