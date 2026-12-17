package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

type assistantFilePeer struct{ root *os.Root }

func (assistantFilePeer) Close() error                       { return nil }
func (assistantFilePeer) Getwd() (string, error)             { return "/work", nil }
func (assistantFilePeer) Open(string) (io.ReadCloser, error) { return nil, fs.ErrNotExist }
func (r assistantFilePeer) ReadDir(dir string) ([]fs.FileInfo, error) {
	if dir != "/work" && !strings.HasPrefix(dir, "/work/") {
		return nil, fs.ErrNotExist
	}
	rel := "."
	if dir != "/work" {
		rel = strings.TrimPrefix(dir, "/work/")
	}
	f, err := r.root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdir(-1)
}
func (r assistantFilePeer) Rename(from, to string) error {
	return r.root.Rename(strings.TrimPrefix(from, "/work/"), strings.TrimPrefix(to, "/work/"))
}
func (r assistantFilePeer) Mkdir(name string) error {
	if name == "/work/denied" {
		return &fs.PathError{Op: "mkdir", Path: "/private/secret", Err: fs.ErrPermission}
	}
	return r.root.Mkdir(strings.TrimPrefix(name, "/work/"), 0700)
}
func (r assistantFilePeer) Remove(name string) error {
	return r.root.Remove(strings.TrimPrefix(name, "/work/"))
}

func assistantFilePanel(t *testing.T) (*workspace, *browser, func(string)) {
	t.Helper()
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 720, Scale: 1}}
	v := a.doc.Mount(h)
	t.Cleanup(v.Close)
	x := chatTestTerminal(t, a, "lab")
	p := Profile{Name: "Lab", Protocol: "SSH", Address: "lab.example", User: "tester", Port: 22}
	x.profile = &p
	a.tabs = []*tab{x}
	a.active, a.aiTarget = x, x
	a.hostPanelOpen = true
	if a.controlList == nil {
		a.buildControlPanel()
	}
	key := fileSession{profile: fileProfile(p), owner: x}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	for _, name := range []string{"说明.txt", ".hidden"} {
		if err := root.WriteFile(name, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return assistantFilePeer{root}, nil }, nil)
	t.Cleanup(func() { w.Close(); <-w.Done() })
	b := &browser{app: a, fileSession: key, ctx: t.Context(), worker: w, dir: "/work", listID: 1}
	a.fileViews = map[fileSession]*browser{key: b}
	a.fileView = b
	b.initUI()
	b.entries = []sftpclient.Entry{{Name: "说明.txt", Size: 4, Owner: "private-user"}, {Name: "link", Mode: fs.ModeSymlink, LinkTarget: "/private-path"}, {Name: ".hidden"}}
	b.shown = b.entries[:2]
	a.setFilesExpanded(true)
	return a, b, func(label string) {
		t.Helper()
		v.Event(fego.Event{Kind: fego.Paint})
		n := h.node(label)
		if n.ID == 0 {
			t.Fatal("missing control", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "press"})
	}
}

func assistantFileResult(t *testing.T, b *browser, op sftpclient.Operation) sftpclient.Result {
	t.Helper()
	select {
	case r := <-b.worker.Results():
		if r.Operation != op {
			t.Fatal(r.Operation, op)
		}
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("no worker result")
	}
	return sftpclient.Result{}
}

func TestAssistantRemoteWorkflow(t *testing.T) {
	a, b, _ := assistantFilePanel(t)
	var ref chatDirectory
	if _, err := a.runAssistantAction(assistantCall{name: "prepare_download", fileName: "link", directory: &chatDirectory{view: b, listID: b.listID, dir: b.dir}}); err == nil {
		t.Fatal("downloaded link")
	}
	run := func(c assistantCall) (string, error) {
		c.directory = &ref
		if wait, err := a.prepareChatDirectory(&ref); err != nil || wait != nil {
			t.Fatal(err, wait)
		}
		dispatch := a.startAssistantAction(t.Context(), c)
		if dispatch.job != nil {
			op := sftpclient.OperationRename
			if c.name == "create_remote_folder" {
				op = sftpclient.OperationCreateDirectory
			}
			result := assistantFileResult(t, b, op)
			if result.ChangeID == 0 || result.Err != nil {
				t.Fatal(result)
			}
			b.result(result)
			b.result(assistantFileResult(t, b, sftpclient.OperationList))
		}
		return dispatch.outcome(t.Context())
	}
	request := func(_ context.Context, h []chatTurn, _ *tokenUsage) (string, error) {
		prompt := h[len(h)-1].Content
		if !strings.Contains(prompt, "Session tool results") {
			return `{"sshsail_tool":"list_remote_files"}`, nil
		}
		if !strings.Contains(prompt, "说明.txt") || strings.Contains(prompt, "private") || strings.Contains(prompt, ".hidden") {
			t.Fatal(prompt)
		}
		return `{"sshsail_tool":"rename_remote_file","name":"说明.txt","new_name":"new.txt"}`, nil
	}
	var approved []string
	consent := func(c assistantCall) error { approved = append(approved, c.name); return nil }
	receipt, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "rename"}}, aiPrefs{Permission: autoReview}, request, consent, run, &tokenUsage{})
	if err != nil || !strings.Contains(receipt, "new.txt") || strings.Join(approved, ",") != "list_remote_files,rename_remote_file" {
		t.Fatal(receipt, err, approved)
	}
	if !strings.Contains(receipt, "已将") || strings.Contains(receipt, "已提交") {
		t.Fatal(receipt)
	}
	ref = chatDirectory{}
	if text, err := run(assistantCall{name: "create_remote_folder", fileName: "docs"}); err != nil || !strings.Contains(text, "已新建") {
		t.Fatal(text, err)
	}
	ref = chatDirectory{}
	for _, c := range []assistantCall{
		{name: "create_remote_folder", fileName: ".hidden"},
		{name: "rename_remote_file", fileName: "new.txt", destination: ".hidden"},
		{name: "delete_remote_file", fileName: ".hidden"},
		{name: "prepare_download", fileName: ".hidden"},
	} {
		if _, err := run(c); err == nil {
			t.Fatal(c.name)
		}
	}
	b.listID++
	if _, err := a.prepareChatDirectory(&ref); !errors.Is(err, errChatDirectoryChanged) {
		t.Fatal(err)
	}
}

func TestAssistantRemoteDeleteConfirmation(t *testing.T) {
	a, b, press := assistantFilePanel(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	open := func() assistantDispatch {
		d := &chatDirectory{view: b, listID: b.listID, dir: b.dir}
		dispatch := a.startAssistantAction(ctx, assistantCall{name: "delete_remote_file", fileName: "说明.txt", directory: d})
		if dispatch.err != nil || a.currentDialog() == nil || dispatch.job == nil {
			t.Fatal(dispatch.err)
		}
		return dispatch
	}
	d := open()
	press("取消")
	if _, err := d.outcome(ctx); err == nil || err.Error() != "已取消删除远程项目" {
		t.Fatal(err)
	}
	d = open()
	b.listID++
	press("确定")
	if _, err := d.outcome(ctx); err == nil || err.Error() != errChatDirectoryChanged.Error() {
		t.Fatal(err)
	}
	// A sentinel operation makes the check deterministic even with a slow worker.
	b.worker.CreateDirectory("/work/docs")
	assistantFileResult(t, b, sftpclient.OperationCreateDirectory)
	d = open()
	press("确定")
	result := assistantFileResult(t, b, sftpclient.OperationRemoveFile)
	if result.Err != nil || result.Removed != 1 {
		t.Fatal(result)
	}
	b.result(result)
	if text, err := d.outcome(ctx); err != nil || text != "已删除远程项目「说明.txt」" {
		t.Fatal(text, err)
	}
	b.result(assistantFileResult(t, b, sftpclient.OperationList))
	if text, _ := (assistantCall{}).chatFileList(b.shown); strings.Contains(text, "说明.txt") {
		t.Fatal(text)
	}

}

func TestAssistantRemoteWait(t *testing.T) {
	a, b, _ := assistantFilePanel(t)
	b.loading = true
	d := new(chatDirectory)
	wait, err := a.prepareChatDirectory(d)
	if err != nil || wait == nil {
		t.Fatal(err)
	}
	b.result(sftpclient.Result{Operation: sftpclient.OperationList, ListID: b.listID - 1})
	select {
	case <-wait:
		t.Fatal("stale list released request")
	default:
	}
	b.result(sftpclient.Result{Operation: sftpclient.OperationList, ListID: b.listID, Path: b.dir, Entries: b.entries})
	select {
	case <-wait:
	default:
		t.Fatal("request did not wake")
	}
	if ready, err := a.prepareChatDirectory(d); ready != nil || err != nil {
		t.Fatal(ready, err)
	}
	b.listFailed = true
	if _, err := a.runAssistantAction(assistantCall{name: "list_remote_files", directory: d}); err == nil {
		t.Fatal("used stale listing")
	}
}

func TestAssistantRemoteValidation(t *testing.T) {
	for _, arg := range []string{
		`"enter_remote_folder","name":".."`, `"enter_remote_folder","name":"docs/logs"`,
		`"enter_remote_folder","name":"/etc"`, `"parent_remote_folder","name":"other"`,
		`"refresh_remote_files","path":"/"`, `"remote_directory","more":true`,
		`"prepare_download","name":"../x"`, `"prepare_download","name":"x","local":"/tmp"`,
		`"delete_remote_file","name":"/"`, `"delete_remote_file","name":"*"`, `"delete_remote_file","name":".."`,
		`"delete_remote_file","name":"a\\b"`, `"delete_remote_file","name":"a\u202ex"`,
		`"rename_remote_file","name":"x","new_name":"/root"`, `"list_remote_files","path":"etc"`,
		`"prepare_retry","policy":"replace"`, `"create_remote_folder","name":"x/y"`,
	} {
		if _, err := parseAssistantCall(`{"sshsail_tool":` + arg + "}"); err == nil {
			t.Fatal(arg)
		}
	}
	var entries []sftpclient.Entry
	for i := range 140 {
		entries = append(entries, sftpclient.Entry{Name: "Log" + strconv.Itoa(i)})
	}
	entries = append(entries, sftpclient.Entry{Name: "other"})
	raw, err := (assistantCall{filter: "log"}).chatFileList(entries)
	var data struct {
		Matches int
		Items   []any
	}
	if err != nil || json.Unmarshal([]byte(raw), &data) != nil || data.Matches != 140 || len(data.Items) != 100 {
		t.Fatal(raw, err)
	}
}

func TestAssistantRemoteRetry(t *testing.T) {
	a, b, press := assistantFilePanel(t)
	run := func() (string, error) { return a.runAssistantAction(assistantCall{name: "prepare_retry"}) }
	if _, err := run(); err == nil {
		t.Fatal("empty retry")
	}
	dest := filepath.Join(t.TempDir(), "private")
	_, ok := b.worker.QueueDownload("/missing", dest, false, sftpclient.ExistingFail)
	if !ok || assistantFileResult(t, b, sftpclient.OperationDownload).Err == nil {
		t.Fatal("expected failed download")
	}
	answer, err := run()
	if err != nil || strings.Contains(answer, dest) || a.currentDialog() == nil {
		t.Fatal(answer, err)
	}
	old := b.worker.Transfers(nil)[0].ID
	a.aiTarget = nil
	press("续传")
	if b.worker.Transfers(nil)[0].ID != old {
		t.Fatal("retried after unlink")
	}
}

func TestAssistantRemoteChain(t *testing.T) {
	a, b, _ := assistantFilePanel(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var ref chatDirectory
	steps := []string{
		`{"sshsail_tool":"list_remote_files"}`,
		`{"sshsail_tool":"create_remote_folder","name":"docs","more":true}`,
		`{"sshsail_tool":"create_remote_folder","name":"logs","more":true}`,
		`{"sshsail_tool":"rename_remote_file","name":"docs","new_name":"manual","more":true}`,
		`{"sshsail_tool":"list_remote_files"}`,
		`{"sshsail_tool":"create_remote_folder","name":"denied","more":true}`,
	}
	i := 0
	request := func(_ context.Context, h []chatTurn, _ *tokenUsage) (string, error) {
		prompt := h[len(h)-1].Content
		if i >= len(steps) || strings.Contains(prompt, "private") || strings.Contains(prompt, "已提交") {
			t.Fatal("unexpected continuation or disclosure", i, prompt)
		}
		if i >= 2 && i <= 4 && strings.Contains(prompt, "list_remote_files") {
			t.Fatal("stale listing retained", prompt)
		}
		if i == 5 && (!strings.Contains(prompt, "manual") || !strings.Contains(prompt, "logs") || !strings.Contains(prompt, "list_remote_files")) {
			t.Fatal("missing new listing", prompt)
		}
		i++
		return steps[i-1], nil
	}
	run := func(c assistantCall) (string, error) {
		c.directory = &ref
		if b.loading {
			wait, err := a.prepareChatDirectory(&ref)
			if wait == nil || err != nil {
				t.Fatal("lost own refresh", err)
			}
			b.result(assistantFileResult(t, b, sftpclient.OperationList))
			select {
			case <-wait:
			default:
				t.Fatal("refresh still pending")
			}
		}
		if ready, err := a.prepareChatDirectory(&ref); ready != nil || err != nil {
			t.Fatal(ready, err)
		}
		d := a.startAssistantAction(ctx, c)
		if d.job != nil {
			op := sftpclient.OperationCreateDirectory
			if c.name == "rename_remote_file" {
				op = sftpclient.OperationRename
			}
			result := assistantFileResult(t, b, op)
			stale := result
			stale.ChangeID += 10
			b.result(stale)
			select {
			case <-d.job.done:
				t.Fatal("unrelated result completed this operation")
			default:
			}
			b.result(result)
		}
		return d.outcome(ctx)
	}
	answer, err := runAppChat(ctx, []chatTurn{{Role: "user", Content: "organize folders"}}, aiPrefs{Permission: allowAll}, request, func(c assistantCall) error { t.Fatal(c.name); return nil }, run, &tokenUsage{})
	if err == nil || err.Error() != "没有权限操作该远程项目" || i != len(steps) || strings.Count(answer, "已新建") != 2 || !strings.Contains(answer, "重命名") || strings.Contains(answer, "private") {
		t.Fatal(answer, err, i)
	}
}

func TestAssistantRemoteDirectoryChangedDuringAction(t *testing.T) {
	a, b, _ := assistantFilePanel(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ref := &chatDirectory{view: b, listID: b.listID, dir: b.dir}
	d := a.startAssistantAction(ctx, assistantCall{name: "create_remote_folder", fileName: "docs", directory: ref, more: true})
	if d.err != nil {
		t.Fatal(d.err)
	}
	b.listID++
	b.result(assistantFileResult(t, b, sftpclient.OperationCreateDirectory))
	if _, err := d.outcome(ctx); err == nil || !strings.Contains(err.Error(), "后续操作已停止") || ref.listID != 1 {
		t.Fatal(err, ref.listID)
	}
	if _, err := a.prepareChatDirectory(ref); !errors.Is(err, errChatDirectoryChanged) {
		t.Fatal(err)
	}
}

func TestAssistantRemoteCloseBeforeResult(t *testing.T) {
	a, b, _ := assistantFilePanel(t)
	b.ctx, b.cancel = context.WithCancel(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	d := a.startAssistantAction(ctx, assistantCall{name: "create_remote_folder", fileName: "docs", directory: &chatDirectory{view: b, listID: b.listID, dir: b.dir}})
	if d.err != nil || d.job == nil {
		t.Fatal(d.err)
	}
	a.closeFiles(b)
	if _, err := d.outcome(ctx); err == nil || !strings.Contains(err.Error(), "无法确认") {
		t.Fatal(err)
	}
}

func TestAssistantRemoteLateDelete(t *testing.T) {
	a, b, press := assistantFilePanel(t)
	ctx, cancel := context.WithCancel(t.Context())
	d := a.startAssistantAction(ctx, assistantCall{name: "delete_remote_file", fileName: "说明.txt", directory: &chatDirectory{view: b, listID: b.listID, dir: b.dir}})
	cancel()
	press("确定")
	if d.err != nil || b.chatChange != nil {
		t.Fatal("accepted stale confirmation", d.err)
	}
	b.worker.CreateDirectory("/work/docs")
	assistantFileResult(t, b, sftpclient.OperationCreateDirectory)
}

func TestAssistantRemoteFailureMessages(t *testing.T) {
	for _, tc := range []struct {
		err     error
		removed int
		want    string
	}{
		{fs.ErrNotExist, 0, "不存在"},
		{sftpclient.ErrDestinationExists, 0, "同名"},
		{sftpclient.ErrCanceled, 0, "中断"},
		{errors.New("private server response"), 0, "失败"},
		{fs.ErrPermission, 2, "部分"},
	} {
		s := chatFileFailure(sftpclient.Result{Err: tc.err, Removed: tc.removed})
		if !strings.Contains(s, tc.want) || strings.Contains(s, "private") || localize("en", s) == s {
			t.Fatal(s)
		}
	}
}

func TestAssistantRemoteNavigationChain(t *testing.T) {
	a, b, _ := assistantFilePanel(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	steps := []string{
		`{"sshsail_tool":"create_remote_folder","name":"资料","more":true}`,
		`{"sshsail_tool":"list_remote_files"}`,
		`{"sshsail_tool":"remote_directory"}`,
		`{"sshsail_tool":"enter_remote_folder","name":"资料","more":true}`,
		`{"sshsail_tool":"create_remote_folder","name":"资料","more":true}`,
		`{"sshsail_tool":"enter_remote_folder","name":"资料","more":true}`,
		`{"sshsail_tool":"parent_remote_folder","more":true}`,
		`{"sshsail_tool":"parent_remote_folder","more":true}`,
		`{"sshsail_tool":"refresh_remote_files","more":true}`,
		`{"sshsail_tool":"list_remote_files"}`,
		"已返回起始目录",
	}
	var ref chatDirectory
	var index, asks int
	request := func(_ context.Context, h []chatTurn, _ *tokenUsage) (string, error) {
		prompt := h[len(h)-1].Content
		if index >= len(steps) {
			t.Fatal("unexpected call")
		}
		switch index {
		case 3:
			if !strings.Contains(prompt, "/work") || !strings.Contains(prompt, "说明.txt") {
				t.Fatal(prompt)
			}
		case 4, 5, 6, 7, 8, 9:
			if strings.Contains(prompt, "/work") || strings.Contains(prompt, "list_remote_files") {
				t.Fatal("previous folder leaked", prompt)
			}
		case 10:
			if !strings.Contains(prompt, "说明.txt") || !strings.Contains(prompt, "folder") {
				t.Fatal("new listing missing", prompt)
			}
		}
		index++
		return steps[index-1], nil
	}
	run := func(c assistantCall) (string, error) {
		c.directory = &ref
		if b.loading {
			b.result(assistantFileResult(t, b, sftpclient.OperationList))
		}
		if wait, err := a.prepareChatDirectory(&ref); err != nil || wait != nil {
			t.Fatal(err, wait)
		}
		d := a.startAssistantAction(ctx, c)
		if d.job != nil {
			op := sftpclient.OperationList
			if c.name == "create_remote_folder" {
				op = sftpclient.OperationCreateDirectory
			}
			r := assistantFileResult(t, b, op)
			if op == sftpclient.OperationList {
				stale := r
				stale.ListID--
				b.result(stale)
				select {
				case <-d.job.done:
					t.Fatal("stale listing completed navigation")
				default:
				}
			}
			b.result(r)
		}
		return d.outcome(ctx)
	}
	answer, err := runAppChat(ctx, []chatTurn{{Role: "user", Content: "创建两级资料目录，返回两级并刷新"}}, aiPrefs{Permission: autoReview}, request, func(assistantCall) error { asks++; return nil }, run, &tokenUsage{})
	if err != nil || asks != len(steps)-1 || index != len(steps) || strings.Count(answer, "已进入") != 2 || strings.Count(answer, "已返回远程") != 2 || b.dir != "/work" || !ref.current(b) {
		t.Fatal(answer, err, asks, index, b.dir)
	}
}

func TestAssistantRemoteNavigationGuards(t *testing.T) {
	a, b, _ := assistantFilePanel(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b.shown[1].LinkDir = true
	ref := &chatDirectory{view: b, listID: b.listID, dir: b.dir}
	for _, name := range []string{"link", "说明.txt", ".hidden", "../x", "/"} {
		d := a.startAssistantAction(ctx, assistantCall{name: "enter_remote_folder", fileName: name, directory: ref})
		if d.err == nil || b.loading {
			t.Fatal("accepted unsafe folder", name)
		}
	}
	b.dir = "/"
	ref.dir = "/"
	if _, err := a.runAssistantAction(assistantCall{name: "parent_remote_folder", directory: ref}); err == nil || b.loading {
		t.Fatal("left root")
	}
	b.dir = "/work"
	ref.dir = b.dir
	b.shown = append(b.shown, sftpclient.Entry{Name: "removed", Mode: fs.ModeDir})
	d := a.startAssistantAction(ctx, assistantCall{name: "enter_remote_folder", fileName: "removed", directory: ref})
	b.result(assistantFileResult(t, b, sftpclient.OperationList))
	if _, err := d.outcome(ctx); err == nil || err.Error() != "远程目录加载失败，请刷新文件面板后重试" || ref.dir != "/work" {
		t.Fatal(err)
	}
	fresh := &chatDirectory{}
	if _, err := a.prepareChatDirectory(fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := a.runAssistantAction(assistantCall{name: "remote_directory", directory: fresh}); err == nil {
		t.Fatal("used failed list")
	}
	d = a.startAssistantAction(ctx, assistantCall{name: "refresh_remote_files", directory: fresh})
	b.result(assistantFileResult(t, b, sftpclient.OperationList))
	if _, err := d.outcome(ctx); err != nil || !fresh.current(b) {
		t.Fatal(err)
	}
}

func TestAssistantRemoteNavigationInterrupted(t *testing.T) {
	for _, cause := range []string{"other list", "follow terminal", "unlink", "close", "cancel", "unexpected path"} {
		t.Run(cause, func(t *testing.T) {
			a, b, _ := assistantFilePanel(t)
			b.ctx, b.cancel = context.WithCancel(t.Context())
			defer b.cancel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			ref := &chatDirectory{view: b, listID: b.listID, dir: b.dir}
			d := a.startAssistantAction(ctx, assistantCall{name: "refresh_remote_files", directory: ref, more: true})
			if d.err != nil || d.job == nil {
				t.Fatal(d.err)
			}
			result := assistantFileResult(t, b, sftpclient.OperationList)
			switch cause {
			case "other list":
				b.read("/work")
			case "follow terminal":
				b.follow, b.pendingFollow, b.lastFollow = true, true, "/work/other"
			case "unlink":
				a.aiTarget = nil
			case "close":
				a.closeFiles(b)
			case "cancel":
				cancel()
			case "unexpected path":
				result.Path = "/unexpected"
			}
			if cause != "close" {
				b.result(result)
			}
			select {
			case <-d.job.done:
				if !d.job.failed || ref.listID != 1 || b.afterChatList != nil {
					t.Fatal("continued after interruption", ref)
				}
			default:
				t.Fatal("navigation did not finish")
			}
		})
	}
}

func TestAssistantRemoteRanking(t *testing.T) {
	for _, args := range []string{
		`"sort":"small"`, `"kind":"device"`, `"sort":"largest","kind":"folder"`,
		`"limit":"0"`, `"limit":"-1"`, `"limit":"101"`, `"limit":"01"`, `"limit":3`,
	} {
		if _, err := parseAssistantCall(`{"sshsail_tool":"list_remote_files",` + args + `}`); err == nil {
			t.Fatal("invalid query", args)
		}
	}
	var rows []sftpclient.Entry
	for i := range 130 {
		rows = append(rows, sftpclient.Entry{Name: strconv.Itoa(i) + ".LOG", Size: int64(i), Owner: "private", ModTime: time.Unix(int64(130-i), 0)})
	}
	rows = append(rows,
		sftpclient.Entry{Name: "a.log", Size: 129},
		sftpclient.Entry{Name: "docs.log", Mode: fs.ModeDir, Size: 1 << 20},
		sftpclient.Entry{Name: "link.log", Mode: fs.ModeSymlink, LinkDir: true, LinkTarget: "private", Size: 1 << 21},
		sftpclient.Entry{Name: "archive", Size: 1 << 30},
	)
	for _, tc := range []struct {
		args          string
		count         int
		first, second string
	}{
		{`"sort":"largest","filter":".log","limit":"2"`, 131, "129.LOG", "a.log"},
		{`"sort":"newest","kind":"file","limit":"2"`, 132, "0.LOG", "1.LOG"},
		{`"kind":"link"`, 1, "link.log", ""},
		{`"kind":"folder"`, 1, "docs.log", ""},
	} {
		c, err := parseAssistantCall(`{"sshsail_tool":"list_remote_files",` + tc.args + `}`)
		if err != nil || !c.needsConsent(autoReview) {
			t.Fatal(err)
		}
		raw, err := c.chatFileList(rows)
		var result struct {
			Matches int
			Items   []struct{ Name, ModifiedUTC string }
		}
		if err != nil || json.Unmarshal([]byte(raw), &result) != nil || strings.Contains(raw, "private") ||
			result.Matches != tc.count || len(result.Items) != min(tc.count, 2) || result.Items[0].Name != tc.first ||
			tc.second != "" && result.Items[1].Name != tc.second {
			t.Fatal(raw, err)
		}
		if c.fileOrder == "newest" {
			if result.Items[0].ModifiedUTC != "1970-01-01T00:02:10Z" || !strings.Contains(c.title("en"), "Up to 2 items") {
				t.Fatal(raw, c.title("en"))
			}
		} else if strings.Contains(raw, "ModifiedUTC") {
			t.Fatal("unrequested timestamp", raw)
		}
	}
	if rows[0].Name != "0.LOG" || rows[len(rows)-1].Name != "archive" {
		t.Fatal("panel order changed")
	}
}
