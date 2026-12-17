package app

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func assistantLibraryWorkspace(t *testing.T) *workspace {
	t.Helper()
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	s := Settings{
		HostGroups:    []string{"Team", "Team/Web"},
		Hosts:         []Profile{{Name: "dev", Group: "Team/Web", Protocol: "SSH", Address: "test.example", Port: 22, User: "private-user"}},
		SnippetGroups: []string{"Ops"},
		Snippets: []snippet{
			{Name: "check", Command: "printf sample"},
			{Name: "check", Group: "Ops", Command: "echo TOKEN=example-secret", ShellScript: true, Run: true, SelectFolder: true, LocalFolder: "private-folder"},
			{Name: "test", Group: "Ops", Command: "echo sample", ShellScript: true, Run: true},
		},
	}
	if err := saveSettings(s); err != nil {
		t.Fatal(err)
	}
	a := &workspace{ctx: t.Context(), w: &fego.Window{}, cfg: s}
	a.build()
	h := ui.NewDocumentTester(a.doc, 1080, 720)
	t.Cleanup(h.Close)
	return a
}

func TestAssistantOrganizeLibrary(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	file := filepath.Join(runningDataDir, notebookIndex)
	if _, err := changeNotes(file, func(l *noteLibrary) error {
		l.Notes = []libraryNote{{ID: rand.Text(), Canvas: true, Title: "web", Groups: []string{"Team/Web"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run := func(raw string) string {
		t.Helper()
		c, err := parseAssistantCall(raw)
		if err != nil || c.name == "" {
			t.Fatal(raw, err)
		}
		got, err := a.runAssistantAction(c)
		if err != nil {
			t.Fatal(raw, err)
		}
		return got
	}
	run(`{"sshsail_tool":"create_host_folder","folder":"Company"}`)
	run(`{"sshsail_tool":"relocate_host_folder","folder":"Team","destination":"Company/Ops"}`)
	group := "Company/Ops/Web"
	book, err := readNoteLibrary(file)
	if err != nil || len(book.Notes) != 1 || !slices.Equal(book.Notes[0].Groups, []string{group}) {
		t.Fatal("lost note link", err)
	}
	if got := run(`{"sshsail_tool":"list_hosts"}`); !strings.Contains(got, group) || strings.Contains(got, "private-user") || strings.Contains(got, "test.example") {
		t.Fatal(got)
	}
	list := run(`{"sshsail_tool":"list_snippets"}`)
	if !strings.Contains(list, "Ops") || !strings.Contains(list, "script") || strings.Contains(list, "example-secret") || strings.Contains(list, "private-folder") || strings.Contains(list, "printf") {
		t.Fatal(list)
	}
	if got := run(`{"sshsail_tool":"read_snippet","snippet":"check","folder":"Ops"}`); strings.Contains(got, "example-secret") || !strings.Contains(got, "[redacted]") {
		t.Fatal(got)
	}
	script := a.cfg.Snippets[1]
	run(`{"sshsail_tool":"create_snippet_folder","folder":"Daily"}`)
	run(`{"sshsail_tool":"move_snippet","snippet":"check","folder":"Ops","destination":"Daily"}`)
	run(`{"sshsail_tool":"rename_snippet","snippet":"check","folder":"Daily","new_name":"daily checks"}`)
	script.Name, script.Group = "daily checks", "Daily"
	s, err := loadSettings()
	if err != nil || s.Snippets[1] != script || s.Hosts[0].Group != group || s.Snippets[0].Name != "check" {
		t.Fatal("persisted data mismatch", err)
	}
	run(`{"sshsail_tool":"move_snippet","snippet":"daily checks","destination":"/"}`)
	if a.cfg.Snippets[1].Group != "" {
		t.Fatal("root move failed")
	}
}

func TestAssistantLibraryGuards(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	before := slices.Clone(a.cfg.Snippets)
	for _, raw := range []string{
		`{"sshsail_tool":"read_snippet","snippet":"check"}`,
		`{"sshsail_tool":"edit_snippet","snippet":"che"}`,
		`{"sshsail_tool":"move_snippet","snippet":"check","folder":"/","destination":"Ops"}`,
		`{"sshsail_tool":"rename_snippet","snippet":"check","folder":"Ops","new_name":"test"}`,
		`{"sshsail_tool":"create_snippet_folder","folder":"Ops"}`,
		`{"sshsail_tool":"rename_snippet_folder","folder":"absent","new_name":"Daily"}`,
		`{"sshsail_tool":"delete_snippet_folder","folder":"Ops"}`,
		`{"sshsail_tool":"list_snippets","folder":"absent"}`,
		`{"sshsail_tool":"create_host_folder","folder":"../Team"}`,
		`{"sshsail_tool":"relocate_host_folder","folder":"Team","destination":"Team/Web/x"}`,
		`{"sshsail_tool":"delete_host_folder","folder":"absent"}`,
		`{"sshsail_tool":"prepare_snippet","snippet":"check","folder":"/"}`,
		`{"sshsail_tool":"prepare_script_batch","snippet":"check","folder":"/"}`,
	} {
		c, err := parseAssistantCall(raw)
		if err != nil {
			t.Fatal(raw, err)
		}
		if _, err = a.runAssistantAction(c); err == nil || a.currentDialog() != nil {
			t.Fatal("unexpected operation", raw)
		}
	}
	for _, raw := range []string{
		`{"sshsail_tool":"prepare_snippet","snippet":"check","command":"ignored"}`,
		`{"sshsail_tool":"delete_snippet","snippet":"check","more":true}`,
		`{"sshsail_tool":"list_snippets","kind":"file"}`,
		`{"sshsail_tool":"rename_snippet_folder","folder":"Ops","new_name":"/"}`,
		`{"sshsail_tool":"delete_snippet_folder","folder":"/"}`,
		`{"sshsail_tool":"delete_snippet_folder","folder":"Ops","more":true}`,
		`{"sshsail_tool":"rename_snippet","snippet":"check","new_name":"  "}`,
		`{"sshsail_tool":"prepare_script_batch","snippet":"test","hosts":["dev"]}`,
		`{"sshsail_tool":"create_host_folder"}`,
	} {
		if _, err := parseAssistantCall(raw); err == nil {
			t.Fatal(raw)
		}
	}
	for _, c := range []assistantCall{
		{name: "delete_snippet", snippetName: "test"},
		{name: "delete_host_folder", folder: "Team"},
		{name: "prepare_script_batch", snippetName: "test"},
	} {
		if _, err := a.runAssistantAction(c); err != nil || a.currentDialog() == nil {
			t.Fatal(c, err)
		}
		a.doc.CloseDialog()
	}
	s, err := loadSettings()
	if err != nil || !slices.Equal(s.Snippets, before) || s.Hosts[0].Group != "Team/Web" || a.scriptBatch != nil {
		t.Fatal("cancelled action changed state", err)
	}
}

type assistantTestLink struct{ sent bool }

func (l *assistantTestLink) send([]byte) bool { l.sent = true; return true }
func (*assistantTestLink) resize(int, int)    {}
func (*assistantTestLink) close()             {}

func TestAssistantSnippetUsesSelectedSession(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	link := &assistantTestLink{}
	target := &tab{title: "local"}
	target.term = &terminalTab{ctx: t.Context(), a: a, tab: target, link: link, screen: term.New(80, 24, 0)}
	a.tabs = []*tab{target}
	a.aiTarget = target
	c := assistantCall{name: "prepare_snippet", snippetName: "check", folder: "/"}
	if _, err := a.runAssistantAction(c); err == nil {
		t.Fatal("inactive target accepted")
	}
	a.active = target
	target.term.shellBusy = true
	if _, err := a.runAssistantAction(c); err == nil {
		t.Fatal("busy target accepted")
	}
	target.term.shellBusy = false
	result, err := a.runAssistantAction(c)
	if err != nil || a.currentDialog() == nil || link.sent || !strings.Contains(result, "local") {
		t.Fatal(result, err)
	}
	a.doc.CloseDialog()
	if link.sent {
		t.Fatal("cancel sent input")
	}
}

func TestAssistantSnippetFolderChain(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	expected := slices.Clone(a.cfg.Snippets)
	steps := []string{
		`{"sshsail_tool":"list_snippets","folder":"Ops","filter":"CHE","kind":"script"}`,
		`{"sshsail_tool":"rename_snippet_folder","folder":"Ops","new_name":"Daily checks","more":true}`,
		`{"sshsail_tool":"list_snippets","folder":"Daily checks","kind":"script"}`,
		"done",
	}
	n := 0
	req := func(_ context.Context, turns []chatTurn, _ *tokenUsage) (string, error) {
		last := turns[len(turns)-1].Content
		if strings.Contains(last, "private-folder") || strings.Contains(last, "example-secret") || strings.Contains(last, "printf") {
			t.Fatal("leaked snippet details")
		}
		switch n {
		case 1:
			if !strings.Contains(last, "check") || strings.Contains(last, "test") || strings.Contains(last, "command") {
				t.Fatal("wrong filtered result", last)
			}
		case 2:
			if strings.Contains(last, "list_snippets") {
				t.Fatal("stale result", last)
			}
		case 3:
			if !strings.Contains(last, "Daily checks") || !strings.Contains(last, "test") {
				t.Fatal(last)
			}
		}
		n++
		return steps[n-1], nil
	}
	got, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "整理指令集"}}, aiPrefs{Permission: allowAll}, req, nil, a.runAssistantAction, &tokenUsage{})
	if err != nil || !strings.HasSuffix(got, "done") || !strings.Contains(got, "Daily checks") || n != 4 {
		t.Fatal(got, err, n)
	}
	expected[1].Group, expected[2].Group = "Daily checks", "Daily checks"
	s, err := loadSettings()
	if err != nil || !slices.Equal(s.Snippets, expected) || !slices.Equal(s.SnippetGroups, []string{"Daily checks"}) {
		t.Fatal("rename did not preserve contents", err)
	}
	root, err := s.assistantSnippetList(assistantCall{folder: "/"})
	if err != nil || strings.Contains(root, "Daily checks") || !strings.Contains(root, "command") {
		t.Fatal(root, err)
	}
}

func TestAssistantSnippetDeletion(t *testing.T) {
	for _, step := range []string{"cancel", "changed", "switched", "success", "nonempty", "folder"} {
		t.Run(step, func(t *testing.T) {
			old := runningDataDir
			runningDataDir = t.TempDir()
			t.Cleanup(func() { runningDataDir = old })
			a, press := assistantScriptFixture(t)
			a.cfg.SnippetGroups = []string{"Ops"}
			if err := saveSettings(a.cfg); err != nil {
				t.Fatal(err)
			}
			call := assistantCall{name: "delete_snippet", snippetName: "check", folder: "/"}
			if step == "nonempty" || step == "folder" {
				call = assistantCall{name: "delete_snippet_folder", folder: "Ops"}
			}
			d := a.startAssistantAction(t.Context(), call)
			checkAssistantReceipt(t, d, "", false)
			if step == "changed" || step == "nonempty" {
				_, err := updateSettings(func(s *Settings) error {
					s.Snippets[0].Command = "changed"
					if step == "nonempty" {
						s.Snippets[0].Group = "Ops"
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if step == "switched" {
				a.aiGeneration++
			}
			if step == "cancel" {
				press("取消")
			} else {
				press("确定")
			}
			switch step {
			case "success", "folder":
				checkAssistantReceipt(t, d, "已删除", false)
			case "switched":
				checkAssistantReceipt(t, d, "未执行删除", true)
			case "cancel":
				checkAssistantReceipt(t, d, "已取消删除", true)
			default:
				checkAssistantReceipt(t, d, "删除失败", true)
				a.doc.CloseDialog()
			}
			s, err := loadSettings()
			if err != nil || (len(s.Snippets) == 2) != (step == "success") || (len(s.SnippetGroups) == 0) != (step == "folder") {
				t.Fatal("unexpected deletion result", err)
			}
			if (step == "changed" || step == "nonempty") && s.Snippets[0].Command != "changed" {
				t.Fatal("lost concurrent modification")
			}
		})
	}
}
