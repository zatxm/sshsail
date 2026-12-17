package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

// One request can span multiple model calls, but must not silently follow the
// file panel into another directory, even on the same SSH connection.
type chatDirectory struct {
	view   *browser
	listID uint64
	dir    string
}

var errChatDirectoryChanged = errors.New("文件面板或目录已变更，请重新操作")

func (c assistantCall) usesDirectory() bool {
	switch c.name {
	case "remote_directory", "parent_remote_folder", "refresh_remote_files", "list_remote_files", "prepare_upload", "prepare_folder_upload":
		return true
	}
	return c.fileName != ""
}

func chatFileName(name string) bool {
	return validLeaf(name) && reviewable(name, 255, false) && strings.TrimSpace(name) == name && !strings.ContainsAny(name, "/\\*?")
}

// Wait only for the panel's own in-flight listing. No polling or second SSH client.
func (a *workspace) prepareChatDirectory(d *chatDirectory) (<-chan struct{}, error) {
	if d == nil {
		return nil, errChatDirectoryChanged
	}
	if a.currentDialog() != nil || a.fileDialogOpen {
		return nil, errors.New("请先关闭当前弹窗")
	}
	if d.view == nil {
		b, err := a.chatFileBrowser(a.aiTarget, true)
		if err != nil {
			return nil, err
		}
		d.view, d.listID = b, b.listID
	}
	b := d.view
	if !b.visible() || b.owner != a.aiTarget || d.listID != b.listID {
		return nil, errChatDirectoryChanged
	}
	if d.dir != "" && b.dir != d.dir {
		return nil, errChatDirectoryChanged
	}
	if b.loading {
		if b.listReady == nil {
			b.listReady = make(chan struct{})
		}
		return b.listReady, nil
	}
	return nil, nil
}

func (d *chatDirectory) current(b *browser) bool {
	return d.bound(b) && !b.listFailed
}

func (d *chatDirectory) bound(b *browser) bool {
	return d != nil && d.view == b && d.listID == b.listID && d.dir == b.dir && b.visible() &&
		!b.loading && !b.pendingFollow
}

func (a *workspace) chatDirectoryAction(c assistantCall, dispatch *assistantDispatch) (string, error) {
	b, err := a.chatFileBrowser(a.aiTarget, false)
	if err != nil {
		return "", err
	}
	d := c.directory
	if d == nil || a.fileDialogOpen || !path.IsAbs(b.dir) || path.Clean(b.dir) != b.dir || !reviewable(b.dir, 4096, false) {
		return "", errChatDirectoryChanged
	}
	if d.dir == "" {
		d.dir = b.dir
	}
	if !d.bound(b) {
		return "", errChatDirectoryChanged
	}
	if c.name == "refresh_remote_files" {
		return b.navigateChatDirectory(dispatch, d, d.dir, a.tr("已刷新远程目录"))
	}
	if b.listFailed {
		return "", errors.New("远程目录加载失败，请刷新文件面板后重试")
	}
	switch c.name {
	case "remote_directory":
		return d.dir, nil
	case "parent_remote_folder":
		if d.dir == "/" {
			return "", errors.New("当前已在远程根目录")
		}
		return b.navigateChatDirectory(dispatch, d, path.Dir(d.dir), a.tr("已返回远程上级目录"))
	case "list_remote_files":
		return c.chatFileList(b.shown)
	}
	if c.name == "prepare_upload" || c.name == "prepare_folder_upload" {
		watch, err := b.beginChatTransfer(c, dispatch)
		if err != nil {
			return "", err
		}
		b.pickUpload(c.name == "prepare_folder_upload", func() bool { return d.current(b) }, watch)
		return a.trf("请为「%s」选择本地上传内容，尚未开始传输", a.assistantSessionLabel(b.owner)), nil
	}
	if !chatFileName(c.fileName) {
		return "", errors.New("请输入当前目录中的单个文件或文件夹名称")
	}
	exists := func(name string) bool {
		return slices.ContainsFunc(b.entries, func(e sftpclient.Entry) bool { return e.Name == name })
	}
	src := path.Join(d.dir, c.fileName)
	if b.chatChange != nil {
		return "", errors.New("请等待上一次远程文件操作完成")
	}
	job := &chatFileChange{receipt: newOperationReceipt(), directory: d, more: c.more}
	queue := func(op sftpclient.Operation, dest string) bool {
		b.changeID++
		if !b.worker.ChangeWithID(b.changeID, op, src, dest) {
			return false
		}
		b.chatChange = job
		return true
	}
	if c.name == "create_remote_folder" {
		if exists(c.fileName) {
			return "", errors.New("当前目录下已存在同名项目")
		}
		job.success = a.trf("已新建远程文件夹「%s」", c.fileName)
		if !queue(sftpclient.OperationCreateDirectory, "") {
			return "", errors.New("操作队列已满")
		}
	} else {
		index := slices.IndexFunc(b.shown, func(e sftpclient.Entry) bool { return e.Name == c.fileName })
		if index < 0 {
			return "", errors.New("当前文件面板中没有该项目，请核对名称和筛选条件")
		}
		entry := b.shown[index]
		valid := a.chatBrowserGuard(b)
		current := func() bool {
			return valid() && d.current(b) && slices.Contains(b.shown, entry)
		}
		switch c.name {
		case "enter_remote_folder":
			if entry.IsLink() || !entry.Mode.IsDir() {
				return "", errors.New("只能进入文件面板中可见的普通文件夹")
			}
			return b.navigateChatDirectory(dispatch, d, src, a.trf("已进入远程文件夹「%s」", c.fileName))
		case "prepare_download":
			if !entry.Mode.IsRegular() && !entry.Mode.IsDir() {
				return "", errors.New("仅支持下载普通文件和文件夹")
			}
			watch, err := b.beginChatTransfer(c, dispatch)
			if err != nil {
				return "", err
			}
			b.pickDownload([]sftpclient.Entry{entry}, current, watch)
			return a.tr("请选择本地下载目录，尚未开始传输"), nil
		case "rename_remote_file":
			if !chatFileName(c.destination) {
				return "", errors.New("请输入有效名称")
			}
			if exists(c.destination) {
				return "", errors.New("当前目录下已存在同名项目")
			}
			job.success = a.trf("已将「%s」重命名为「%s」", c.fileName, c.destination)
			if !queue(sftpclient.OperationRename, path.Join(d.dir, c.destination)) {
				return "", errors.New("操作队列已满")
			}
		case "delete_remote_file":
			detail := b.profile.Name + "\n" + src
			if entry.Mode.IsDir() {
				detail += "\n" + a.tr("选中文件夹中的内容也会删除。")
			}
			message := ui.WrappedText(detail).FillWidth()
			job.success = a.trf("已删除远程项目「%s」", c.fileName)
			confirmed := false
			a.showDialog(a.deleteDialog(a.tr("远程项目"), message, a.deleteButton(func() {
				confirmed = true
				a.doc.CloseDialog()
				if dispatch.ctx.Err() != nil || !current() || b.chatChange != nil {
					job.receipt.finish(errChatDirectoryChanged.Error(), true)
					return
				}
				op := sftpclient.OperationRemoveFile
				if entry.Mode.IsDir() {
					op = sftpclient.OperationRemoveDirectory
				}
				if !queue(op, "") {
					job.receipt.finish("操作队列已满", true)
				}
			})).Width(480), func() {
				if !confirmed {
					job.receipt.finish("已取消删除远程项目", true)
				}
			})
		default:
			return "", errors.New("助手请求了不支持的工具")
		}
	}
	if !a.cfg.AI.ShowSecrets {
		job.success = redactSensitive(job.success)
	}
	dispatch.job = job.receipt
	if c.name == "delete_remote_file" {
		return a.tr("请确认是否删除远程项目"), nil
	}
	return a.trf("已提交「%s」，请在文件面板查看结果", c.title(a.cfg.Language)), nil
}

// Use the panel's existing list request. Rebind the next chat step only
// after that exact request has populated this session's visible browser.
func (b *browser) navigateChatDirectory(dispatch *assistantDispatch, ref *chatDirectory, dest, success string) (string, error) {
	if b.chatChange != nil || b.afterChatList != nil {
		return "", errors.New("请等待上一次远程文件操作完成")
	}
	if !reviewable(dest, 4096, false) {
		return "", errors.New("无效的远程目录")
	}
	guard := b.app.chatBrowserGuard(b)
	if !b.app.cfg.AI.ShowSecrets {
		success = redactSensitive(success)
	}
	b.read(dest)
	if !b.loading {
		return "", errors.New("操作队列已满")
	}
	expected := chatDirectory{view: b, listID: b.listID, dir: dest}
	ctx, receipt := dispatch.ctx, newOperationReceipt()
	dispatch.job = receipt
	b.afterChatList = func() {
		switch {
		case ctx.Err() != nil || !guard() || !b.visible() || b.loading || b.listID != expected.listID || b.pendingFollow:
			receipt.finish(errChatDirectoryChanged.Error(), true)
		case b.listFailed:
			receipt.finish("远程目录加载失败，请刷新文件面板后重试", true)
		case b.dir != expected.dir:
			receipt.finish(errChatDirectoryChanged.Error(), true)
		default:
			*ref = expected
			receipt.finish(success, false)
		}
	}
	return "", nil
}

type chatFileChange struct {
	receipt   *operationReceipt
	directory *chatDirectory
	success   string
	more      bool
}

func (b *browser) finishChatChange(r sftpclient.Result) {
	job := b.chatChange
	if job == nil || r.ChangeID != b.changeID {
		return
	}
	b.chatChange = nil
	if r.Err != nil {
		if r.Removed > 0 && !b.loading {
			b.read(b.dir)
		}
		b.messageError(r.Err.Error())
		job.receipt.finish(chatFileFailure(r), true)
		return
	}
	// Advance the binding only for this request's refresh. A navigation or
	// independent refresh must never make the next step follow a new listing.
	same := job.directory.current(b) && b.app.aiTarget == b.owner
	if !b.loading {
		b.read(b.dir)
	}
	if job.more {
		if !same {
			job.receipt.finish("远程操作已完成，但文件面板已变化，后续操作已停止", true)
			return
		}
		job.directory.listID = b.listID
	}
	job.receipt.finish(job.success, false)
}

// Keep raw server responses, paths and account names in the local file panel.
func chatFileFailure(r sftpclient.Result) string {
	switch {
	case r.Removed > 0:
		return "仅删除了部分远程项目，请刷新文件面板核对"
	case errors.Is(r.Err, sftpclient.ErrCanceled):
		return "远程文件操作已中断，请刷新文件面板核对"
	case errors.Is(r.Err, sftpclient.ErrDestinationExists), errors.Is(r.Err, fs.ErrExist):
		return "当前目录下已存在同名项目"
	case errors.Is(r.Err, fs.ErrPermission):
		return "没有权限操作该远程项目"
	case sftpclient.IsPathNotFound(r.Err):
		return "远程项目不存在，请刷新文件面板"
	default:
		return "远程文件操作失败，请在文件面板查看详情"
	}
}

var chatFileKinds = map[string]string{"file": "普通文件", "folder": "文件夹", "link": "符号链接"}
var chatFileOrders = map[string]string{"largest": "按文件大小降序", "newest": "按修改时间降序"}

func (c assistantCall) validFileQuery() bool {
	if c.fileKind != "" && chatFileKinds[c.fileKind] == "" || c.fileOrder != "" && chatFileOrders[c.fileOrder] == "" {
		return false
	}
	if c.fileOrder == "largest" && c.fileKind != "" && c.fileKind != "file" {
		return false
	}
	if c.fileLimit == "" {
		return true
	}
	n, err := strconv.Atoi(c.fileLimit)
	return err == nil && n >= 1 && n <= 100 && strconv.Itoa(n) == c.fileLimit
}

func chatEntryKind(e sftpclient.Entry) string {
	switch {
	case e.IsLink():
		return "link"
	case e.Mode.IsDir():
		return "folder"
	case e.Mode.IsRegular():
		return "file"
	default:
		return "other"
	}
}

// Keep at most 100 indices, even for a large directory. Never reorder the
// user's panel or include link targets, owner names or file contents.
func (c assistantCall) chatFileList(entries []sftpclient.Entry) (string, error) {
	type item struct {
		Name, Type  string
		Bytes       int64
		ModifiedUTC string `json:",omitempty"`
	}
	report := struct {
		Matches int
		Items   []item
	}{Items: []item{}}
	limit := 100
	if c.fileLimit != "" {
		limit, _ = strconv.Atoi(c.fileLimit)
	}
	filter := strings.ToLower(c.filter)
	kind := c.fileKind
	if c.fileOrder == "largest" {
		kind = "file"
	}
	rank := func(i, j int) int {
		x, y := &entries[i], &entries[j]
		if c.fileOrder == "largest" {
			return cmp.Compare(y.Size, x.Size)
		}
		if x.ModTime.IsZero() != y.ModTime.IsZero() {
			if x.ModTime.IsZero() {
				return 1
			}
			return -1
		}
		return y.ModTime.Compare(x.ModTime)
	}
	rows := make([]int, 0, min(limit, len(entries)))
	for i, e := range entries {
		if kind != "" && chatEntryKind(e) != kind || filter != "" && !strings.Contains(strings.ToLower(e.Name), filter) || !chatFileName(e.Name) {
			continue
		}
		report.Matches++
		pos := len(rows)
		if c.fileOrder != "" {
			// Insert after ties to retain the visible order for equal values.
			pos = sort.Search(len(rows), func(j int) bool { return rank(i, rows[j]) < 0 })
		}
		if pos == limit {
			continue
		}
		if len(rows) < limit {
			rows = append(rows, 0)
		}
		copy(rows[pos+1:], rows[pos:])
		rows[pos] = i
	}
	for _, index := range rows {
		e := entries[index]
		row := item{Name: e.Name, Type: chatEntryKind(e), Bytes: e.Size}
		if c.fileOrder == "newest" && !e.ModTime.IsZero() {
			row.ModifiedUTC = e.ModTime.UTC().Format(time.RFC3339)
		}
		report.Items = append(report.Items, row)
	}
	out, err := json.Marshal(report)
	return string(out), err
}

func (a *workspace) chatBrowserGuard(b *browser) func() bool {
	generation, target := a.aiGeneration, a.aiTarget
	return func() bool {
		return !a.closed && !a.isLocked() && generation == a.aiGeneration && a.aiTarget == target &&
			a.canChooseTerminal(target, "open_session_files") && b.owner == target && b.ctx.Err() == nil && a.fileViews[b.fileSession] == b
	}
}
