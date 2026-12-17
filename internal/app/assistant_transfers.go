package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strconv"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

// Look up a browser by its owning tab, never by host name or the focused panel.
func (a *workspace) chatFileBrowser(t *tab, open bool) (*browser, error) {
	if a.aiTarget != t || !a.canChooseTerminal(t, "open_session_files") {
		return nil, errors.New("请先关联已连接的SSH终端")
	}
	key := fileSession{profile: fileProfile(*t.profile), owner: t}
	if open {
		if b := a.fileViews[key]; b != nil && b.visible() && b.worker != nil && (b.dir != "" || b.loading) {
			return b, nil
		}
		if err := t.profile.validate(); err != nil {
			return nil, err
		}
		a.openFilesFor(*t.profile, t)
	}
	b := a.fileViews[key]
	if b == nil || b.owner != t || b.ctx.Err() != nil || b.worker == nil || open && !b.visible() {
		return nil, errors.New("该会话尚未打开文件面板")
	}
	return b, nil
}

func (a *workspace) assistantTransfer(c assistantCall, d *assistantDispatch) (string, error) {
	name := c.name
	t := a.aiTarget
	if c.usesDirectory() {
		return a.chatDirectoryAction(c, d)
	}
	b, err := a.chatFileBrowser(t, name == "open_session_files")
	if err != nil {
		return "", err
	}
	switch name {
	case "open_session_files":
		return a.trf("已打开「%s」的文件面板", a.assistantSessionLabel(t)), nil
	case "prepare_retry":
		return a.chatRetry(b, c, d)
	case "open_transfer_queue":
		b.transfers()
		return a.trf("已打开「%s」的传输队列", a.assistantSessionLabel(t)), nil
	case "transfer_status":
		return transferReport(b.worker.Transfers(nil))
	}
	return "", errors.New("助手请求了不支持的工具")
}

// Never send filenames, paths, user names, or raw server errors to the model.
func transferReport(tasks []sftpclient.TransferSnapshot) (string, error) {
	var report struct {
		Total, Queued, Running, Paused, Completed, Failed, Canceled, Interrupted int
		ActiveBytesDone, ActiveBytesTotal, BytesPerSecond                        int64
		UnknownSize                                                              int
	}
	report.Total = len(tasks)
	for _, task := range tasks {
		switch task.State {
		case sftpclient.TransferQueued:
			report.Queued++
		case sftpclient.TransferRunning:
			report.Running++
			report.BytesPerSecond += task.BytesPerSecond
		case sftpclient.TransferPaused:
			report.Paused++
		case sftpclient.TransferCompleted:
			report.Completed++
			continue
		case sftpclient.TransferFailed:
			report.Failed++
			continue
		case sftpclient.TransferCanceled:
			report.Canceled++
			continue
		case sftpclient.TransferInterrupted:
			report.Interrupted++
			continue
		default:
			continue
		}
		report.ActiveBytesDone += task.BytesDone
		if task.BytesTotal > 0 {
			report.ActiveBytesTotal += task.BytesTotal
		} else {
			report.UnknownSize++
		}
	}
	out, err := json.Marshal(report)
	return string(out), err
}

// The model never receives local paths or chooses an overwrite policy.
func (a *workspace) chatRetry(b *browser, c assistantCall, d *assistantDispatch) (string, error) {
	var labels []string
	var ids [][2]uint64
	for _, task := range b.worker.Transfers(nil) {
		if task.Retryable {
			labels = append(labels, strconv.FormatUint(task.ID, 10)+" · "+task.Source+" → "+task.Destination)
			ids = append(ids, [2]uint64{task.ID, task.QueueOrder})
		}
	}
	if len(ids) == 0 {
		return "", errors.New("当前会话没有可重试的传输任务")
	}
	choice := ui.Select(labels, 0).FloatingLabel(a.tr("传输任务")).FillWidth()
	watch, err := b.beginChatTransfer(c, d)
	if err != nil {
		return "", err
	}
	b.retryOptions(ui.Column(ui.Text(a.assistantSessionLabel(b.owner)), choice).Gap(8).FillWidth(), func() (uint64, uint64) {
		i := choice.Selected()
		if i < 0 || i >= len(ids) {
			return 0, 0
		}
		return ids[i][0], ids[i][1]
	}, nil, watch)
	return a.tr("请选择传输任务和重试方式"), nil
}

// All updates run on the UI thread. The queue owns the transfer, so stopping
// chat only detaches the observer. One receipt spans local conflict prompts.
type chatTransfer struct {
	b         *browser
	ctx       context.Context
	receipt   *operationReceipt
	guard     func() bool
	progress  func(string)
	id, order uint64
	policy    sftpclient.ExistingPolicy
	stop      func()
	last      string
}

func (b *browser) beginChatTransfer(c assistantCall, d *assistantDispatch) (*chatTransfer, error) {
	if old := b.chatTransfer; old != nil {
		if old.ctx.Err() == nil {
			return nil, errors.New("请等待上一次传输操作完成")
		}
		old.reject("已停止等待，后台任务可能仍在运行")
	}
	d.job = newOperationReceipt()
	w := &chatTransfer{b: b, ctx: d.ctx, receipt: d.job, guard: b.app.chatBrowserGuard(b), progress: c.progress}
	b.chatTransfer = w
	return w, nil
}

// Manual file actions have no observer.
func (w *chatTransfer) valid() bool {
	return w == nil || w.b.chatTransfer == w && w.ctx.Err() == nil && w.guard()
}

func (w *chatTransfer) stopRefresh() {
	if w.stop != nil {
		w.stop()
		w.stop = nil
	}
}

func (w *chatTransfer) reject(reason string) { w.finish(reason, true) }

func (w *chatTransfer) finish(msg string, failed bool) {
	if w == nil || w.b.chatTransfer != w {
		return
	}
	w.b.chatTransfer = nil
	w.stopRefresh()
	w.receipt.finish(msg, failed)
}

func (w *chatTransfer) started(id uint64, ok bool, policy sftpclient.ExistingPolicy) {
	if w == nil {
		return
	}
	if !ok {
		w.reject("操作队列已满")
		return
	}
	w.id, w.policy, w.last = id, policy, ""
	s, found := w.b.worker.Transfer(id)
	if !found {
		w.reject("传输任务已变更，请查看传输队列")
		return
	}
	w.order = s.QueueOrder
	w.refresh()
}

func (w *chatTransfer) refresh() {
	if !w.valid() {
		w.reject("已停止等待，后台任务可能仍在运行")
		return
	}
	s, ok := w.b.worker.Transfer(w.id)
	if !ok || s.QueueOrder != w.order {
		w.reject("传输任务已变更，请查看传输队列")
		return
	}
	switch s.State {
	case sftpclient.TransferCanceled:
		w.reject("已取消传输")
		return
	case sftpclient.TransferInterrupted:
		w.reject("传输中断")
		return
	case sftpclient.TransferCompleted, sftpclient.TransferFailed:
		// Only the worker result can distinguish a conflict from a failure.
		return
	}
	if w.progress != nil {
		if msg := w.b.app.chatTransferProgress(s); msg != w.last {
			w.last = msg
			w.progress(msg)
		}
	}
	if w.b.app.app != nil {
		w.stop = w.b.app.w.After(350*time.Millisecond, func() { w.stop = nil; w.refresh() })
	}
}

func (a *workspace) chatTransferProgress(s sftpclient.TransferSnapshot) string {
	label := "传输"
	switch s.Operation {
	case sftpclient.OperationUpload:
		label = "上传"
	case sftpclient.OperationDownload:
		label = "下载"
	}
	text := a.tr(label) + " · "
	switch s.State {
	case sftpclient.TransferQueued:
		return text + a.tr("已排队")
	case sftpclient.TransferPaused:
		return text + a.tr("已暂停")
	}
	if pct, known := s.Percent(); known {
		text += strconv.Itoa(pct) + "% · " + sizeText(s.BytesDone) + " / " + sizeText(s.BytesTotal)
	} else {
		text += sizeText(s.BytesDone)
	}
	if s.BytesPerSecond > 0 {
		text += " · " + sizeText(s.BytesPerSecond) + "/s"
	}
	return text
}

// Only consume conflicts handled here. Preserve the file panel's normal
// completion, directory refresh and local error handling for other results.
func (b *browser) handleChatTransfer(r sftpclient.Result) bool {
	w := b.chatTransfer
	if w == nil || r.TransferID != w.id {
		return false
	}
	conflict := errors.Is(r.Err, sftpclient.ErrDestinationExists)
	if r.QueueOrder != w.order {
		return conflict
	}
	if !w.valid() {
		w.reject("已停止等待，后台任务可能仍在运行")
		return conflict
	}
	if conflict && b.visible() && !b.app.doc.OverlayOpen() {
		w.stopRefresh()
		if w.progress != nil {
			w.progress(b.app.tr("请选择传输冲突处理方式"))
		}
		b.retryOptions(ui.Text(r.Err.Error()).TextColor(b.app.cfg.colorTheme().Danger).Clip().Tooltip(r.Err.Error()), func() (uint64, uint64) { return r.TransferID, r.QueueOrder }, nil, w)
		return true
	}
	if r.Err != nil {
		msg := "传输失败，请在传输队列查看详情"
		switch {
		case errors.Is(r.Err, sftpclient.ErrCanceled):
			msg = "已取消传输"
		case errors.Is(r.Err, sftpclient.ErrInterrupted):
			msg = "传输中断"
		case conflict:
			msg = "目标已存在，请在传输队列中重试"
		case errors.Is(r.Err, fs.ErrPermission):
			msg = "传输失败，权限不足"
		case sftpclient.IsPathNotFound(r.Err):
			msg = "传输失败，文件或目录不存在"
		}
		w.reject(msg)
		return false
	}
	msg := "传输完成"
	switch {
	case w.policy == sftpclient.ExistingSkip:
		w.finish("传输完成（跳过已有文件）", false)
		return false
	case r.Operation == sftpclient.OperationDownload:
		msg = "下载完成"
	case r.Operation == sftpclient.OperationUpload:
		msg = "上传完成"
	}
	w.finish(b.app.tr(msg)+" · "+sizeText(r.Bytes), false)
	return false
}
