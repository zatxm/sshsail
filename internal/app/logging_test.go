package app

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"go.uber.org/zap"
)

func TestLogLevelsAndRotation(t *testing.T) {
	base := t.TempDir()
	logs := initLogging(base)
	defer logs.close()
	logger := zap.L()
	logger.Debug("hidden debug")
	logger.Info("start")
	logs.configure(logPrefs{Level: "debug"})
	logger.Debug("details")
	logs.configure(logPrefs{Level: "warn"})
	logger.Info("hidden info")
	logger.Warn("notice", logError(errors.New("password=private-value https://user:private-value@example.invalid")))
	logs.configure(logPrefs{Level: "error"})
	logger.Warn("hidden warning")
	for range 5 {
		logger.Error("failure")
	}
	dir := filepath.Join(base, logsFolder)
	now := time.Now()
	raw, err := os.ReadFile(filepath.Join(dir, now.Format(logLayout)))
	got := string(raw)
	if err != nil || strings.Contains(got, "hidden") || strings.Contains(got, "private-value") || !strings.Contains(got, "start") || !strings.Contains(got, "details") || !strings.Contains(got, "notice") || strings.Count(got, "failure") != 5 {
		t.Fatal(err, got)
	}
	next := now.AddDate(0, 0, 1)
	if _, err := logs.writer.writeAt(next, []byte("tomorrow\n")); err != nil {
		t.Fatal(err)
	}
	files, err := listLogs(dir, false)
	if err != nil || len(files) != 2 || files[0].name != next.Format(logLayout) || files[0].info.Size() != 9 {
		t.Fatal(files, err)
	}
	if got := (logPrefs{Level: "trace", Days: -2}).normalized(); got != (logPrefs{Level: "info"}) {
		t.Fatal(got)
	}
}

func TestLogRetention(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 4, 0, 5, 0, 0, time.FixedZone("test", 8*3600))
	path := func(age int) string { return filepath.Join(dir, now.AddDate(0, 0, -age).Format(logLayout)) }
	put := func(name string) {
		t.Helper()
		if err := os.WriteFile(name, []byte("test log\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, age := range []int{0, 1, 6, 7, 8, 15} {
		put(path(age))
	}
	put(path(30) + ".gz")
	put(filepath.Join(dir, "other.log"))
	put(filepath.Join(dir, "sshsail.log"))
	put(path(20) + ".bak")
	l := &appLogs{writer: dailyLog{dir: dir}}
	check := func(p logPrefs, want []int) {
		t.Helper()
		l.prefs = p
		if err := l.clean(now, p); err != nil {
			t.Fatal(err)
		}
		files, err := listLogs(dir, false)
		var names []string
		for _, item := range files {
			names = append(names, item.name)
		}
		var expected []string
		for _, age := range want {
			expected = append(expected, filepath.Base(path(age)))
		}
		if err != nil || !slices.Equal(names, expected) {
			t.Fatal(err, names, expected)
		}
	}
	check(logPrefs{}, []int{0, 1, 6, 7, 8, 15})
	check(logPrefs{Compress: true, Days: 15}, []int{0, 1, 6})
	for _, age := range []int{7, 8} {
		f, err := os.Open(path(age) + ".gz")
		if err != nil {
			t.Fatal(err)
		}
		z, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(z)
		z.Close()
		f.Close()
		if err != nil || string(b) != "test log\n" {
			t.Fatal(err, string(b))
		}
	}
	for _, name := range []string{path(15), path(15) + ".gz", path(30) + ".gz"} {
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(name, err)
		}
	}
	check(logPrefs{Days: 1}, []int{0})
	files, err := listLogs(dir, true)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	for _, path := range []string{filepath.Join(dir, "other.log"), filepath.Join(dir, "sshsail.log"), path(20) + ".bak"} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLogPages(t *testing.T) {
	path := filepath.Join(t.TempDir(), time.Now().Format(logLayout))
	var lines []string
	for i := range 51 {
		lines = append(lines, fmt.Sprintf("%d-%s", i, strings.Repeat("日志", 450)))
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(lines)
	var got []string
	for end := int64(-1); end != 0; {
		page, prev, err := readLogPage(path, end)
		if err != nil || len(page) > 20 || end > 0 && prev >= end {
			t.Fatal(len(page), prev, err)
		}
		got = append(got, page...)
		end = prev
	}
	if !slices.Equal(got, lines) {
		t.Fatalf("got %d rows, expected %d", len(got), len(lines))
	}
}

func TestLogSettingsAndViewer(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	defer func() { runningDataDir = old }()
	dir := filepath.Join(runningDataDir, logsFolder)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	name := time.Now().Format(logLayout)
	for _, file := range []string{name, name + ".gz", "sshsail.log"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(`{"level":"error","ts":"2026-12-18T13:00:00.000+0800","msg":"示例错误","error":"failed"}`+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	logs := initLogging(runningDataDir)
	defer logs.close()
	a := &workspace{ctx: t.Context(), w: &fego.Window{}, logs: logs}
	a.build()
	a.logsPage()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	paint()
	if h.node(name+".gz").ID != 0 || h.node("sshsail.log").ID != 0 {
		t.Fatal("archived or legacy entry shown")
	}
	act := func(label, action, idx string) {
		t.Helper()
		for _, n := range h.nodes {
			if n.Label == label && n.Role != "text" && n.Role != "label" && !n.Bounds.Empty() {
				v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: idx})
				paint()
				return
			}
		}
		t.Fatalf("control missing: %s", label)
	}
	act("日志级别", "select", "0")
	act("压缩归档", "press", "")
	act("自动删除", "select", "4")
	s, err := loadSettings()
	if err != nil || s.Logs != (logPrefs{Level: "debug", Compress: true, Days: 15}) {
		t.Fatal(s.Logs, err)
	}
	act(name, "press", "")
	if h.node("示例错误").ID == 0 || a.page != "log-viewer" {
		t.Fatal("missing log details")
	}
	a.logsPage()
	paint()
	zap.L().Info("before deletion")
	act("删除"+name, "press", "")
	if a.currentDialog() == nil || a.page != "logs" {
		t.Fatal("delete should only show confirmation")
	}
	act("取消", "press", "")
	path := filepath.Join(dir, name)
	if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), "before deletion") {
		t.Fatal("cancel must preserve existing log", err)
	}
	act("删除"+name, "press", "")
	act("确定", "press", "")
	if _, err := os.Stat(path); !os.IsNotExist(err) || h.node("暂无记录").ID == 0 {
		t.Fatal("confirmed log still present", err)
	}
	for _, other := range []string{name + ".gz", "sshsail.log"} {
		if _, err := os.Stat(filepath.Join(dir, other)); err != nil {
			t.Fatal(err)
		}
	}
	zap.L().Info("after deletion")
	if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), "after deletion") || strings.Contains(string(data), "before deletion") {
		t.Fatal("new entries should go to a fresh file", err)
	}
	act("刷新", "press", "")
	act("查看日志", "press", "")
	if h.node("after deletion").ID == 0 {
		t.Fatal("replacement log missing")
	}
}

func TestLogDeletionRejectsReplacedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, time.Now().Format(logLayout))
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	files, err := listLogs(dir, false)
	if err != nil || len(files) != 1 || !files[0].matches(dir) {
		t.Fatal(files, err)
	}
	// Simulate another instance replacing the file during confirmation.
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	w := dailyLog{dir: dir}
	if err := w.remove(files[0]); err == nil {
		t.Fatal("stale deletion was accepted")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "new" {
		t.Fatal("replacement file changed", err)
	}
}

func TestLogBackgroundCleanup(t *testing.T) {
	base := t.TempDir()
	l := initLogging(base)
	defer l.close()
	done := make(chan struct{}, 1)
	l.notify = func() { done <- struct{}{} }
	dir := l.writer.dir
	path := filepath.Join(dir, time.Now().AddDate(0, 0, -10).Format(logLayout))
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	l.configure(logPrefs{Compress: true})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for range 50 {
				if _, err := l.writer.Write([]byte("line\n")); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for log cleanup")
	}
	if _, err := os.Stat(path + ".gz"); err != nil {
		t.Fatal(err)
	}
	entries, err := listLogs(dir, false)
	if err != nil || len(entries) != 1 || entries[0].info.Size() != 750 {
		t.Fatal(entries, err)
	}
	if err := os.WriteFile(path, []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := archiveLog(path); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwriting existing archive", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "different" {
		t.Fatal("source not preserved")
	}
}
