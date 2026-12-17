package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
	"github.com/zatxm/sshsail/internal/term"
)

func TestRecordingInterleavedUTF8(t *testing.T) {
	r := &terminalRecording{active: true, cols: 90, rows: 26}
	data := []byte("字")
	r.append(time.Second/2, terminalRecordingOutput, data[:1])
	r.append(time.Second, terminalRecordingInput, []byte("echo\r"))
	r.append(2*time.Second, terminalRecordingOutput, data[1:])
	r.stop()
	r.append(3*time.Second, terminalRecordingOutput, []byte("after stop"))
	f, err := decodeRecordingFile(encodeAsciicast(r, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	if f.cols != 90 || f.rows != 26 || f.duration() != 2*time.Second || len(f.events) != 2 ||
		f.events[0].direction != terminalRecordingInput || string(f.events[0].data) != "echo\r" ||
		f.events[1].direction != terminalRecordingOutput || string(f.events[1].data) != "字" {
		t.Fatalf("round trip: %+v", f)
	}
}

func TestRecordingSizeAndForeignFormats(t *testing.T) {
	r := &terminalRecording{active: true}
	data := bytes.Repeat([]byte("x"), terminalRecordingMaxChunk)
	for range terminalRecordingMaxBytes / len(data) {
		r.append(0, terminalRecordingOutput, data)
	}
	r.append(time.Second, terminalRecordingOutput, data)
	if !r.truncated || r.active || r.bytes != terminalRecordingMaxBytes {
		t.Fatal("limit failed", r.bytes)
	}
	f, err := decodeRecordingFile([]byte("{\"version\":3,\"term\":{\"cols\":800,\"rows\":24}}\n[1,\"o\",\"a\"]\n[0.5,\"m\",\"m\"]\n[0.25,\"o\",\"b\"]\n"))
	if err != nil || f.cols != castMaxCols || f.duration() != 1750*time.Millisecond {
		t.Fatal(f, err)
	}

	if _, err := decodeRecordingFile([]byte("invalid")); err == nil {
		t.Fatal("accepted an invalid recording")
	}
}

func TestGroupedSnippetFilterAndPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := Settings{SnippetGroups: []string{"deploy", "empty"}, Snippets: []snippet{{Name: "services", Group: "deploy", Command: "docker ps", Run: true}, {Name: "time", Command: "date"}}}
	if err := saveSettings(s); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadSettings()
	if err != nil || !slices.Equal(s.Snippets, loaded.Snippets) || !slices.Equal(s.SnippetGroups, loaded.SnippetGroups) {
		t.Fatal(loaded, err)
	}
	a := workspace{cfg: loaded, controlQueries: map[controlKind]string{snippetSection: "docker deploy"}, collapsedSnippets: map[string]bool{"deploy": true}}
	rows := a.snippetRows(nil)
	if len(rows) != 2 || rows[0].text != "deploy" || rows[1].text != "services" || !rows[1].grouped {
		t.Fatal(rows)
	}
	delete(a.controlQueries, snippetSection)
	rows = a.snippetRows(nil)
	if len(rows) != 3 || rows[0].text != "time" || rows[2].text != "empty" {
		t.Fatal(rows)
	}
}

func TestSendSnippetToSelectedTerminal(t *testing.T) {
	template := " echo {{who:world}}\r\ndocker ps --format '{{.Names}}'\x03"
	command, ok := applySnippetVariables(sanitizeSnippetCommand(template), map[string]string{"who": "test"})
	if !ok || command != " echo test\ndocker ps --format '{{.Names}}'" {
		t.Fatal(command, ok)
	}
	input := &inputCapture{}
	tab := terminalTab{screen: term.New(80, 24, 0), link: input, recording: &terminalRecording{active: true, wall: time.Now()}}
	tab.screen.Write([]byte("\x1b[?2004h"))
	tab.sendSnippet(command, true, false)
	want := append(term.EncodePaste(command, true), '\r')
	if !bytes.Equal(input.Bytes(), want) || len(tab.recording.events) != 1 || !bytes.Equal(tab.recording.events[0].data, want) {
		t.Fatalf("sent %q", input.Bytes())
	}
	input.Reset()
	tab.sendSnippet("date ", false, false)
	if input.String() != "date " {
		t.Fatalf("draft %q", input.String())
	}
}

func TestRunShellScriptSnippet(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{app: fego.NewApp()}
	a.build()
	a.buildControlPanel()
	input := &inputCapture{}
	dest := &tab{title: "Shell"}
	dest.term = &terminalTab{a: a, tab: dest, ctx: t.Context(), screen: term.New(80, 24, 0), link: input}
	other := &tab{title: "Other shell"}
	other.term = &terminalTab{a: a, tab: other, ctx: t.Context(), screen: term.New(80, 24, 0), link: &inputCapture{}}
	a.tabs, a.active = []*tab{dest, other}, dest
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 800, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	act := func(label, verb, value string) {
		t.Helper()
		view.Event(fego.Event{Kind: fego.Paint})
		i := slices.IndexFunc(host.nodes, func(n fego.AccessNode) bool {
			return n.Label == label && (verb != "select" || n.Role == "button")
		})
		if i < 0 {
			t.Fatalf("missing control %q", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: host.nodes[i].ID, Action: verb, Text: value})
	}

	const choicePrompt = "按回车或输入 1 完成测试，输入 2 测试密码框："
	const passwordPrompt = "请输入测试密码："
	script := "#!/bin/sh\nprintf '" + choicePrompt + " '; IFS= read -r choice\nprintf '" + passwordPrompt + " '; IFS= read -r password\n[ \"$choice\" = 2 ] && [ \"$password\" = 'test secret' ] || exit 4\nfor word in \"it's ready\"; do\n\tprintf '%s\\n' \"$word\t$choice\"\ndone\ncat <<'EOF'\n{{literal}}\nEOF\nexit 7\n"
	a.snippetForm(-1, snippet{})
	view.Event(fego.Event{Kind: fego.Paint})
	if host.node("导入Shell脚本").ID != 0 || host.node("选择本地文件夹").ID != 0 {
		t.Fatal("ordinary command form shows script inputs")
	}
	act("指令类型", "select", "1")
	view.Event(fego.Event{Kind: fego.Paint})
	if host.node("导入Shell脚本").ID == 0 || host.node("选择本地文件夹").ID != 0 {
		t.Fatal("script form should only show the folder picker once uploads are enabled")
	}
	act("名称", "setValue", "Test script")
	act("Shell脚本", "setValue", script)
	act("上传文件", "press", "")
	view.Event(fego.Event{Kind: fego.Paint})
	upload, choose := host.node("上传文件"), host.node("选择本地文件夹")
	if choose.ID == 0 || choose.Bounds.Min.X-upload.Bounds.Max.X != 8 ||
		choose.Bounds.Min.Y+choose.Bounds.Max.Y != upload.Bounds.Min.Y+upload.Bounds.Max.Y {
		t.Fatalf("folder picker is not adjacent to the upload switch: %v, %v", upload.Bounds, choose.Bounds)
	}
	act("保存", "press", "")
	loaded, err := loadSettings()
	if err != nil || len(loaded.Snippets) != 1 || !loaded.Snippets[0].ShellScript || !loaded.Snippets[0].SelectFolder || loaded.Snippets[0].Command != script {
		t.Fatalf("saved script: %+v, %v", loaded.Snippets, err)
	}
	preset := filepath.Join(t.TempDir(), "preselected folder")
	if err := os.Mkdir(preset, 0700); err != nil {
		t.Fatal(err)
	}
	a.cfg.Snippets[0].LocalFolder = preset
	a.snippetForm(0, a.cfg.Snippets[0])
	view.Event(fego.Event{Kind: fego.Paint})
	if host.node(preset).ID == 0 || host.node("清除预选文件夹").ID == 0 {
		t.Fatal("the edit form did not display the saved folder")
	}
	act("保存", "press", "")
	if saved, err := loadSettings(); err != nil || len(saved.Snippets) != 1 || saved.Snippets[0].LocalFolder != preset {
		t.Fatalf("preselected folder was not persisted: %+v, %v", saved.Snippets, err)
	}

	a.pickSnippet(dest.term)
	act("指令集", "select", "0")
	if input.Len() != 0 {
		t.Fatal("selecting the script sent terminal input")
	}
	view.Event(fego.Event{Kind: fego.Paint})
	if host.node("运行脚本").ID == 0 {
		t.Fatal("script action is unavailable")
	}
	act("运行脚本", "press", "")
	view.Event(fego.Event{Kind: fego.Paint})
	if a.doc.OverlayOpen() || host.node("选择本地文件夹").ID == 0 || host.node(preset).ID == 0 || !host.node("运行脚本").Disabled || host.node("脚本输入").ID != 0 {
		t.Fatal("the run should show the preset and wait for folder inspection in the right pane")
	}
	target, ok := dest.term.scriptTarget()
	if !ok {
		t.Fatal("local terminal cannot run script")
	}
	panel := a.buildScriptPanel("Test script", target)
	a.setScriptPaneVisible(true)
	view.Event(fego.Event{Kind: fego.Paint})
	if a.doc.OverlayOpen() || host.node("脚本运行").Bounds.Min.X < 600 || host.node("脚本输入").ID == 0 {
		t.Fatal("script interface did not open in the right pane")
	}
	if node := sessionButton(host, "脚本运行"); node.ID != 0 {
		t.Fatal("script run should not be in the session footer")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	channel, err := target.open(ctx, script, shellSnippetCommand(script), "")
	if err != nil {
		t.Fatal(err)
	}
	defer channel.close()
	stop := context.AfterFunc(ctx, channel.close)
	defer stop()
	sent := 0
	panel.run.send = func(data []byte) bool {
		sent++
		return channel.send(data)
	}
	panel.refresh()
	var out bytes.Buffer
	choice, password := false, false
	err = channel.read(func(data []byte) bool {
		out.Write(data)
		panel.run.writeOutput(data, false)
		panel.refresh()
		if !choice && strings.Contains(out.String(), choicePrompt+" ") {
			act("脚本输入", "setValue", "2")
			view.Event(fego.Event{Kind: fego.Paint})
			if field := host.node("脚本输入"); field.Value != "2" || field.Disabled || host.node("显示密码").ID != 0 || host.node("密码输入").ID != 0 {
				t.Fatalf("choice was not visible: %q", field.Value)
			}
			act("脚本输入", "focus", "")
			view.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter"})
			choice = true
		}
		if !password && strings.Contains(out.String(), passwordPrompt+" ") {
			act("输入密码", "setValue", "test secret")
			view.Event(fego.Event{Kind: fego.Paint})
			if field := host.node("输入密码"); field.Value == "test secret" || field.Value == "" {
				t.Fatal("password was not masked in the editor")
			}
			act("显示密码", "press", "")
			view.Event(fego.Event{Kind: fego.Paint})
			if host.node("输入密码").Value != "test secret" || host.node("隐藏密码").ID == 0 {
				t.Fatal("password eye did not reveal the draft")
			}
			a.active = other
			a.showPage("", ui.Box())
			view.Event(fego.Event{Kind: fego.Paint})
			if field := host.node("输入密码"); !field.Disabled || field.Value == "test secret" || !host.node("发送").Disabled {
				t.Fatal("another session exposed or enabled the script reply")
			}
			act("发送", "press", "")
			if sent != 1 {
				t.Fatal("another session could send the password")
			}
			a.active = dest
			a.showPage("", ui.Box())
			act("显示密码", "press", "")
			view.Event(fego.Event{Kind: fego.Paint})
			if field := host.node("输入密码"); field.Disabled || field.Value != "test secret" {
				t.Fatal("returning to the script session lost the password draft")
			}
			act("发送", "press", "")
			password = true
		}
		return true
	})
	result, failed := a.scriptRunResult(err, false)
	panel.run.done, panel.run.failed, panel.run.result = true, failed, result
	panel.refresh()
	view.Event(fego.Event{Kind: fego.Paint})
	if result != "脚本执行失败（退出码 7）" || !failed || host.node(result).ID == 0 {
		t.Fatalf("unexpected script result: %s (%v), output %q", result, err, out.String())
	}
	if !choice || !password || !strings.Contains(out.String(), "it's ready\t2\r\n{{literal}}") ||
		strings.Contains(out.String(), "test secret") || input.Len() != 0 {
		t.Fatalf("incorrect prompt handling or terminal isolation: %q", out.String())
	}
	transcript := panel.run.grid.Text()
	if !strings.Contains(transcript, choicePrompt+" 2") ||
		!strings.Contains(transcript, passwordPrompt+" ***********") || strings.Contains(transcript, "test secret") {
		t.Fatalf("incorrect reply display: %q", transcript)
	}
	if result, failed := a.scriptRunResult(nil, false); result != "脚本执行成功" || failed {
		t.Fatalf("unexpected success result: %q", result)
	}
	a.snippetForm(0, a.cfg.Snippets[0])
	act("清除预选文件夹", "press", "")
	act("保存", "press", "")
	if saved, err := loadSettings(); err != nil || len(saved.Snippets) != 1 || saved.Snippets[0].LocalFolder != "" || !saved.Snippets[0].SelectFolder {
		t.Fatalf("clearing the preset should keep manual folder selection: %+v, %v", saved.Snippets, err)
	}
}

func TestShellScriptTargetsCurrentSession(t *testing.T) {
	a := &workspace{app: fego.NewApp(), cfg: Settings{Snippets: []snippet{
		{Name: "Command", Command: "pwd"},
		{Name: "Script", Command: "printf '%s\\n' ran >> ran.txt", ShellScript: true},
	}}}
	a.build()
	a.buildControlPanel()
	newTab := func(title string) *tab {
		session := &tab{title: title}
		session.term = &terminalTab{a: a, tab: session, ctx: t.Context(), screen: term.New(80, 24, 0), link: &inputCapture{}, localDir: t.TempDir()}
		return session
	}
	current, other := newTab("Current shell"), newTab("Other shell")
	a.tabs, a.active = []*tab{current, other}, current
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 800, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	t.Cleanup(a.stopScriptRun)
	act := func(label, verb, value string) {
		t.Helper()
		view.Event(fego.Event{Kind: fego.Paint})
		for _, n := range host.nodes {
			if n.Label == label && (verb != "select" || n.Role == "button") {
				view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: verb, Text: value})
				return
			}
		}
		t.Fatalf("missing control %q", label)
	}
	a.pickSnippet(current.term)
	act("指令集", "select", "0")
	act("发送到", "select", "2")
	view.Event(fego.Event{Kind: fego.Paint})
	if host.node("Other shell").Role != "checkbox" {
		t.Fatal("ordinary commands lost their target selector")
	}
	act("Other shell", "press", "")
	act("指令集", "select", "1")
	view.Event(fego.Event{Kind: fego.Paint})
	if host.node("发送到").ID != 0 || host.node("Other shell").Role == "checkbox" {
		t.Fatal("script shows controls for other sessions")
	}
	a.active = other
	act("运行脚本", "press", "")
	view.Event(fego.Event{Kind: fego.Paint})
	if a.scriptPanel != nil || host.node("请在当前会话重新打开指令集").ID == 0 {
		t.Fatal("a stale picker can start a script after a tab switch")
	}
	a.active = current
	act("运行脚本", "press", "")
	if a.scriptPanel == nil || a.scriptPanel.run.target.dir != current.term.localDir {
		t.Fatal("script did not bind to the current session")
	}
	file := filepath.Join(current.term.localDir, "ran.txt")
	for deadline := time.Now().Add(3 * time.Second); ; {
		data, err := os.ReadFile(file)
		if err == nil && string(data) == "ran\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("script did not run in the current session: %q, %v", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(other.term.localDir, "ran.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected script output in the other session: %v", err)
	}
}

func TestScriptFolderArgument(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	folder := filepath.Join(dir, "中文 'folder' $(ignored)")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	const script = `printf '%s\n' "$#" "$1"`
	target := scriptRunTarget{dir: dir}
	channel, err := target.open(ctx, script, shellSnippetCommand(script), folder)
	if err != nil {
		t.Fatal(err)
	}
	defer channel.close()
	stop := context.AfterFunc(ctx, channel.close)
	defer stop()
	var got bytes.Buffer
	if err = channel.read(func(data []byte) bool { got.Write(data); return true }); err != nil {
		t.Fatal(err)
	}
	if output := strings.ReplaceAll(got.String(), "\r\n", "\n"); output != "1\n"+folder+"\n" {
		t.Fatalf("local script did not receive the folder as one argument: %q", output)
	}
	remoteCommand := shellSnippetFolderCommand(script) + " " + shellQuote(folder)
	output, err := exec.CommandContext(ctx, "sh", "-c", remoteCommand).CombinedOutput()
	if err != nil || string(output) != "1\n"+folder+"\n" {
		t.Fatalf("remote script did not receive the folder as one argument: %q, %v", output, err)
	}
}

func TestUploadScriptDirectory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	remoteDirectory := t.TempDir()
	opener := func() func() (sftpclient.Remote, error) {
		remote := newSFTPFixture(t, remoteDirectory)
		return func() (sftpclient.Remote, error) { return remote, nil }
	}
	source := t.TempDir()
	if err := os.Mkdir(filepath.Join(source, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	contents := map[string]string{".hidden file": "hidden", "nested/file": "payload"}
	for name, text := range contents {
		if err := os.WriteFile(filepath.Join(source, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, size, err := sftpclient.InspectUploadDirectory(ctx, source)
	if err != nil || files != 2 || size != 13 {
		t.Fatalf("wrong folder preview: %d, %d, %v", files, size, err)
	}
	const destination = "uploaded folder"
	percent := 0
	receipt, err := uploadScriptDirectory(ctx, opener(), source, destination, func(value int) { percent = value })
	if err != nil || percent != 100 || receipt != filepath.Join(remoteDirectory, destination) {
		t.Fatalf("wrong upload result: %q, %d, %v", receipt, percent, err)
	}
	for name, text := range contents {
		data, err := os.ReadFile(filepath.Join(receipt, name))
		if err != nil || string(data) != text {
			t.Fatalf("wrong uploaded file %q: %q, %v", name, data, err)
		}
	}
	if receipt, err = uploadScriptDirectory(ctx, opener(), source, destination, func(int) {}); receipt != "" || !errors.Is(err, sftpclient.ErrDestinationExists) {
		t.Fatalf("existing destination approved for execution: %q, %v", receipt, err)
	}
	if receipt, err = uploadScriptDirectory(ctx, opener(), filepath.Join(source, ".hidden file"), "regular-file", func(int) {}); receipt != "" || !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("a regular file was accepted as a directory: %q, %v", receipt, err)
	}
	stopping, stop := context.WithCancel(ctx)
	defer stop()
	openCanceled := opener()
	receipt, err = uploadScriptDirectory(stopping, func() (sftpclient.Remote, error) {
		stop()
		return openCanceled()
	}, source, "canceled", func(int) {})
	if receipt != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled upload approved for execution: %q, %v", receipt, err)
	}
}

func TestScriptUploadReusesEmptyDirectory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	root, source := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "new"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	const name = "existing"
	destination := filepath.Join(root, name)
	if err := os.Mkdir(destination, 0750); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	approved := 0
	declined := errors.New("kept directory")
	upload := func() (string, error) {
		return uploadScriptDirectoryWithApproval(ctx, func() (sftpclient.Remote, error) {
			return newSFTPFixture(t, root), nil
		}, source, name, func(int) {}, func(string) error { approved++; return declined })
	}
	got, err := upload()
	if got != destination || err != nil || approved != 0 {
		t.Fatalf("empty directory triggered conflict: %q, approvals=%d, %v", got, approved, err)
	}
	after, err := os.Stat(destination)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("the existing empty directory was replaced", err)
	}
	if got, err := os.ReadFile(filepath.Join(destination, "new")); err != nil || string(got) != "fixture" {
		t.Fatalf("uploaded file: %q, %v", got, err)
	}
	if err := os.Remove(filepath.Join(destination, "new")); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(destination, ".hidden")
	if err := os.WriteFile(hidden, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = upload()
	if got != "" || !errors.Is(err, declined) || approved != 1 {
		t.Fatalf("a hidden file did not prevent automatic upload: %q, approvals=%d, %v", got, approved, err)
	}
	if value, err := os.ReadFile(hidden); err != nil || string(value) != "keep" {
		t.Fatalf("existing hidden file changed: %q, %v", value, err)
	}
}

func TestScriptUploadRebuildRequiresApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	root, source := t.TempDir(), t.TempDir()
	const name = "existing folder"
	destination := filepath.Join(root, name)
	old := filepath.Join(destination, "old")
	if err := os.MkdirAll(filepath.Join(destination, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{old, filepath.Join(destination, "sub", "old nested"), filepath.Join(source, "new")} {
		if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	approveCalls := 0
	run := func(approve func(string) error) (string, error) {
		return uploadScriptDirectoryWithApproval(ctx, func() (sftpclient.Remote, error) {
			return newSFTPFixture(t, root), nil
		}, source, name, func(int) {}, func(path string) error {
			if path != destination {
				t.Errorf("confirming wrong destination: %s", path)
			}
			approveCalls++
			return approve(path)
		})
	}
	declined := errors.New("kept directory")
	if receipt, err := run(func(string) error { return declined }); receipt != "" || !errors.Is(err, declined) {
		t.Fatalf("declined replacement: %q, %v", receipt, err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("declining lost the existing data", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("declining still uploaded a file")
	}
	if receipt, err := run(func(string) error { return nil }); receipt != destination || err != nil {
		t.Fatalf("confirmed replacement: %q, %v", receipt, err)
	}
	if approveCalls != 2 {
		t.Fatalf("got %d approval requests", approveCalls)
	}
	if _, err := os.Stat(filepath.Join(destination, "sub")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the existing directory was merged")
	}
	if _, err := os.Stat(filepath.Join(destination, "new")); err != nil {
		t.Fatal("the new directory was not uploaded", err)
	}
}

func TestScriptPasswordPromptRecognition(t *testing.T) {
	cases := []struct {
		output string
		secret bool
	}{
		{"按回车或输入 1 完成测试，输入 2 测试密码框：", false},
		{"Enter 1 to finish or 2 to test the password field: ", false},
		{"Password:\r\nChoose 1 or 2: ", false},
		{"Password: choose 1 or 2 instead", false},
		{"请输入测试密码：", true},
		{"[sudo: 验证] 密 码：", true},
		{"[sudo] password for root: ", true},
		{"dev@example.test's password: ", true},
		{"Enter passphrase for key '/somewhere with spaces/old key': ", true},
		{"Password:\r\n", true},
	}
	for _, tc := range cases {
		for _, width := range []int{16, 56} {
			run := scriptRun{grid: term.New(width, 16, 0)}
			for _, chunk := range []string{tc.output[:len(tc.output)/2], tc.output[len(tc.output)/2:]} {
				run.writeOutput([]byte(chunk), false)
			}
			if got := run.waitingForPassword(); got != tc.secret {
				t.Errorf("width %d: prompt %q classified as secret=%t, want %t", width, tc.output, got, tc.secret)
			}
		}
	}
}

func TestScriptMasksPasswordEchoAcrossReads(t *testing.T) {
	run := scriptRun{
		grid: term.New(80, 12, 0),
		send: func(data []byte) bool { return string(data) == "密码testing\r" },
	}
	run.grid.Write([]byte("Password: "))
	if !run.reply("密码testing", true) || run.waitingForPassword() {
		t.Fatal("submitted reply was not sent or the password prompt was not cleared")
	}
	run.writeOutput([]byte("echo: 密码test"), false)
	if strings.Contains(run.grid.Text(), "密码test") {
		t.Fatal("a partial password was displayed")
	}
	run.writeOutput([]byte("ing\r\nNext: "), false)
	got := run.grid.Text()
	if !strings.Contains(got, "Password: *********") || !strings.Contains(got, "echo: *********") ||
		!strings.Contains(got, "Next:") || strings.Contains(got, "密码testing") {
		t.Fatalf("unexpected script transcript: %q", got)
	}
}

func TestReadShellSnippet(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ filename, content, want, problem string }{
		{"example.SH", "\ufeff#!/bin/sh\r\n\tprintf '你好\\n'\r\n", "#!/bin/sh\n\tprintf '你好\\n'\n", ""},
		{"example.txt", "pwd", "", "请选择.sh文件"},
		{"binary.sh", "\x00\xff", "", "请选择UTF-8编码的Shell脚本"},
		{"empty.sh", " \r\n\t", "", "脚本文件为空"},
		{"large.sh", strings.Repeat("x", maxShellSnippetBytes+1), "", "脚本过长，无法在终端直接运行"},
		{"quoted.sh", strings.Repeat("'", maxShellSnippetBytes/4), "", "脚本过长，无法在终端直接运行"},
	} {
		t.Run(tc.filename, func(t *testing.T) {
			file := filepath.Join(dir, tc.filename)
			if err := os.WriteFile(file, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := readShellSnippet(file)
			if tc.problem == "" {
				if err != nil || got != tc.want {
					t.Fatalf("imported %q, %v", got, err)
				}
			} else if err == nil || err.Error() != tc.problem || got != "" {
				t.Fatalf("unexpected import result: %d bytes, %v", len(got), err)
			}
		})
	}
}

func TestQuickCommandReadiness(t *testing.T) {
	for _, tc := range []struct{ name, prompt, start, finish string }{
		{"plain serial prompt", "router> ", "\r\noutput\r\n", "router> "},
		{"bash readline", "\x1b[?2004huser:~$ ", "\r\n\x1b[?2004l", "\x1b[?2004huser:/tmp$ "},
		{"shell integration", "\x1b]133;A\a% \x1b]133;B\a", "\x1b]133;C\a\r\n", "\x1b]133;D;0\a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tab := terminalTab{screen: term.New(80, 24, 0), link: &inputCapture{}}
			tab.watchPrompt()
			output := func(line string) {
				before := tab.screen.Modes().BracketedPaste
				tab.screen.Write([]byte(line))
				tab.noteOutput([]byte(line), before)
			}
			output(tc.prompt)
			tab.send([]byte("sleep 5"))
			output("sleep 5")
			tab.send([]byte("\r"))
			if tab.canSendSnippet() {
				t.Fatal("submit left the action enabled")
			}
			output(tc.start)
			output("working\r\n")
			if tab.canSendSnippet() {
				t.Fatal("output re-enabled the action")
			}
			output(tc.finish)
			if !tab.canSendSnippet() {
				t.Fatal("return to prompt did not enable the action")
			}
			output("\x1b[?1049h")
			if tab.canSendSnippet() {
				t.Fatal("alternate-screen program accepts a command")
			}
			output("\x1b[?1049l")
			tab.command = "sleep 4"
			if tab.canSendSnippet() {
				t.Fatal("foreground process accepts a command")
			}
		})
	}
}

func TestHostFileKeysSharedAcrossProfiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := "/offline-volume/test.key"
	h := Profile{Name: "stub", Protocol: "SSH", Address: "localhost", Port: 22, Key: path}
	if err := saveSettings(Settings{Hosts: []Profile{h, h}}); err != nil {
		t.Fatal(err)
	}
	s, err := loadSettings()
	if err != nil || !slices.Equal(s.KeyFiles, []string{path}) {
		t.Fatal(s.KeyFiles, err)
	}
	s.Hosts = nil
	s.rememberKeyFile(path)
	if err = saveSettings(s); err != nil {
		t.Fatal(err)
	}
	s, err = loadSettings()
	if err != nil || !slices.Equal(s.KeyFiles, []string{path}) {
		t.Fatal(s.KeyFiles, err)
	}
	auth, err := sshAuthentication(h)
	if err != nil || !slices.Equal(auth.IdentityFiles, []string{path}) {
		t.Fatal(auth.IdentityFiles, err)
	}
}

func TestAssistantScriptLocalExit(t *testing.T) {
	a, _ := assistantScriptFixture(t)
	target, _ := a.aiTarget.term.scriptTarget()
	panel := a.buildScriptPanel("private-script", target)
	d := assistantDispatch{job: newOperationReceipt()}
	panel.receipt = d.job
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	panel.run.cancel = cancel
	ch, err := target.open(ctx, "printf private-output; exit 7", "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer ch.close()
	err = ch.read(func(data []byte) bool { panel.run.grid.Write(data); return true })
	a.completeScript(panel, err, false, false)
	checkAssistantReceipt(t, d, "退出码 7", true)
	text, err := a.runAssistantAction(assistantCall{name: "script_status"})
	if err != nil || !strings.Contains(text, `"ExitCode":7`) || strings.Contains(text, "private") {
		t.Fatal(text, err)
	}
}
