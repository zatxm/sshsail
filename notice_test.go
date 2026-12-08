package main

import (
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestNoticeFitsTextAndWrapsOnNarrowWindows(t *testing.T) {
	a := &workspace{w: &fego.Window{}}
	a.build()
	a.settings()
	const scale = float32(1.33)
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1330, Height: 980, Scale: scale}}
	view := a.doc.Mount(host)
	defer view.Close()
	paint := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	a.notice("已复制")
	paint()
	short := a.toast.card.Bounds()
	if short.W < 40 || short.W > 100 || host.node("已复制").Bounds.Empty() {
		t.Fatalf("short text did not get a compact notice: %v", short)
	}
	mediumMessage := "恢复完成，原备份已保存到备份目录。"
	a.notice(mediumMessage)
	paint()
	medium := a.toast.card.Bounds()
	if medium.W <= short.W || medium.H > short.H+1 || !host.node("已复制").Bounds.Empty() {
		t.Fatalf("the next notice did not replace and fit the new message: %v", medium)
	}
	host.Width = 390
	view.Event(fego.Event{Kind: fego.Resize})
	a.notice(strings.Repeat("连接超时，请检查网络连接后重试。", 8))
	paint()
	long := a.toast.bounds(scale)
	if long.Dy() <= int(medium.H*scale)+20 || long.Min.X < 0 || long.Max.X >= host.Width {
		t.Fatalf("long notice failed to wrap inside the window: %v", long)
	}
	a.update.progress.show("正在下载并校验安装包", "关闭")
	paint()
	if notice, progress := a.toast.bounds(scale), a.update.progress.bounds(scale); notice.Empty() || progress.Empty() || notice.Max.Y > progress.Min.Y {
		t.Fatalf("notice and download progress overlap: %v and %v", notice, progress)
	}
	a.notice("")
	paint()
	if !a.toast.bounds(scale).Empty() || a.update.progress.bounds(scale).Empty() {
		t.Fatal("dismissing a notice affected the download progress")
	}
}
