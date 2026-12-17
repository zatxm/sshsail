package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAssistantNoteOrganization(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	steps := []string{
		`{"sshsail_tool":"create_notebook","folder":"运维","more":true}`,
		`{"sshsail_tool":"list_notes"}`,
		`{"sshsail_tool":"create_note_section","folder":"运维/临时","more":true}`,
		`{"sshsail_tool":"create_note_section","folder":"运维/巡检","more":true}`,
		`{"sshsail_tool":"create_note","folder":"运维/临时","title":"草稿","content":"private body","more":true}`,
		`{"sshsail_tool":"open_note","folder":"运维/临时","title":"草稿","more":true}`,
		`{"sshsail_tool":"list_notes"}`,
		`{"sshsail_tool":"rename_note","folder":"运维/临时","title":"草稿","new_name":"Nginx 巡检","more":true}`,
		`{"sshsail_tool":"move_note","folder":"运维/临时","title":"Nginx 巡检","destination":"运维/巡检","more":true}`,
		`{"sshsail_tool":"link_note_host","folder":"运维/巡检","title":"Nginx 巡检","host":"dev","more":true}`,
		`{"sshsail_tool":"list_notes","host":"dev","filter":"nginx","folder":"运维/巡检"}`,
		"整理完成",
	}
	var canvas *notebookCanvas
	i, asked := 0, 0
	request := func(_ context.Context, history []chatTurn, _ *tokenUsage) (string, error) {
		if i >= len(steps) {
			t.Fatal("unexpected extra turn")
		}
		prompt := history[len(history)-1].Content
		if strings.Contains(prompt, "private") || strings.Contains(prompt, "test.example") {
			t.Fatal("private metadata or content exposed", prompt)
		}
		switch i {
		case 2:
			if !strings.Contains(prompt, "notebooks") || !strings.Contains(prompt, "运维") {
				t.Fatal("empty notebook not found", prompt)
			}
		case 6:
			canvas = a.notes.canvas
		case 8:
			if strings.Contains(prompt, `"list_notes"`) {
				t.Fatal("outdated listing", prompt)
			}
		case 11:
			if !strings.Contains(prompt, "Direct") || !strings.Contains(prompt, "list_notes") {
				t.Fatal("missing host association", prompt)
			}
		}
		i++
		return steps[i-1], nil
	}
	answer, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "整理巡检笔记"}}, aiPrefs{Permission: autoReview}, request, func(assistantCall) error { asked++; return nil }, a.runAssistantAction, &tokenUsage{})
	if err != nil || i != len(steps) || asked != len(steps)-1 || !strings.Contains(answer, "整理完成") {
		t.Fatal(err, i, asked, answer)
	}
	n := a.notes
	if canvas == nil || n.canvas != canvas || n.canvas.page.text() != "private body" || n.notebook.section != "运维/巡检" || n.notebook.title.Text() != "Nginx 巡检" || n.base.Folder != n.notebook.section || n.dirty {
		t.Fatal("editor state was lost or stale")
	}
	lib, err := readNoteLibrary(n.file)
	if err != nil || len(lib.Notes) != 1 || lib.Notes[0].ID != canvas.id || lib.Notes[0].Title != "Nginx 巡检" || lib.Notes[0].Folder != "运维/巡检" || !slices.Equal(lib.Notes[0].Hosts, []string{"dev"}) {
		t.Fatal(lib, err)
	}
}

func TestAssistantNoteHostFilters(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	file := filepath.Join(runningDataDir, notebookIndex)
	if _, err := changeNotes(file, func(l *noteLibrary) error {
		l.addNotebookPage(libraryNote{Canvas: true, ID: "one", Title: "Web", Folder: "Ops/A", Groups: []string{"Team/Web"}, Hosts: []string{"private-host"}})
		l.addNotebookPage(libraryNote{Canvas: true, ID: "two", Title: "Other", Folder: "Ops/A", Hosts: []string{"dev"}})
		l.addNotebookPage(libraryNote{Canvas: true, ID: "three", Title: "Web", Folder: "private-book/B"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	call := assistantCall{name: "link_note_host", noteTitle: "Web", host: "dev", folder: "Ops/A"}
	for range 2 {
		if _, err := a.runAssistantAction(call); err != nil {
			t.Fatal(err)
		}
	}
	check := func(direct bool) {
		t.Helper()
		text, err := a.runAssistantAction(assistantCall{name: "list_notes", host: "dev", filter: "weB"})
		if err != nil || strings.Contains(text, "private") || strings.Contains(text, "Other") || !strings.Contains(text, "ViaGroup") || strings.Contains(text, "Direct") != direct {
			t.Fatal(text, err)
		}
	}
	check(true)
	call.name = "unlink_note_host"
	if msg, err := a.runAssistantAction(call); err != nil || !strings.Contains(msg, "仍通过主机目录关联") {
		t.Fatal(msg, err)
	}
	check(false)
	if _, err := a.runAssistantAction(call); err == nil {
		t.Fatal("inherited link mistaken for direct one")
	}
	lib, err := readNoteLibrary(file)
	if err != nil || !slices.Equal(lib.Notes[0].Hosts, []string{"private-host"}) || !slices.Equal(lib.Notes[0].Groups, []string{"Team/Web"}) || a.notes != nil {
		t.Fatal(lib, err)
	}
}

func TestAssistantNoteConflicts(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	file := filepath.Join(runningDataDir, notebookIndex)
	if _, err := changeNotes(file, func(l *noteLibrary) error {
		l.addNotebookPage(libraryNote{ID: "a", Canvas: true, Title: "memo", Folder: "Ops/A"})
		l.addNotebookPage(libraryNote{ID: "b", Canvas: true, Title: "memo", Folder: "Ops/B"})
		l.addNotebookPage(libraryNote{ID: "c", Canvas: true, Title: "other", Folder: "Ops/A"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"sshsail_tool":"create_notebook","folder":"Ops"}`,
		`{"sshsail_tool":"create_note_section","folder":"Missing/A"}`,
		`{"sshsail_tool":"move_note","title":"memo","folder":"Ops/A","destination":"Ops/B"}`,
		`{"sshsail_tool":"move_note","title":"other","destination":"Ops/Missing"}`,
		`{"sshsail_tool":"rename_note","title":"other","new_name":"memo"}`,
		`{"sshsail_tool":"link_note_host","title":"memo","host":"dev"}`,
		`{"sshsail_tool":"link_note_host","title":"other","host":"de"}`,
		`{"sshsail_tool":"list_notes","host":"missing"}`,
	} {
		c, err := parseAssistantCall(raw)
		if err != nil {
			t.Fatal(err, raw)
		}
		if _, err := a.runAssistantAction(c); err == nil {
			t.Fatal("unexpected success", raw)
		}
	}
	c := assistantCall{name: "rename_note", noteTitle: "memo", folder: "Ops/A", destination: "new"}
	cancel := errors.New("declined")
	if _, err := c.execute(t.Context(), aiPrefs{Permission: autoReview}, func(assistantCall) error { return cancel }, a.runAssistantAction); !errors.Is(err, cancel) {
		t.Fatal(err)
	}
	n := a.loadNotes()
	before := n.lib.Notes[0]
	if before.Folder != "Ops/A" || before.Title != "memo" || len(before.Hosts) != 0 || n.lib.Notes[2].Title != "other" {
		t.Fatal("changed after refusal", n.lib)
	}
	if _, err := changeNotes(file, func(l *noteLibrary) error { l.Notes[0].ID = "replacement"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := n.organizeAssistantNote(c, before, nil); err == nil {
		t.Fatal("renamed replacement page")
	}
}

func TestAssistantNoteParameters(t *testing.T) {
	for _, raw := range []string{
		`{"sshsail_tool":"create_notebook","folder":"Book/A"}`,
		`{"sshsail_tool":"create_note_section","folder":"Book"}`,
		`{"sshsail_tool":"create_note_section","folder":"Book/ A"}`,
		`{"sshsail_tool":"move_note","title":"N","destination":"../bad"}`,
		`{"sshsail_tool":"move_note","title":"N","destination":"A/B/C"}`,
		`{"sshsail_tool":"rename_note","title":"N","new_name":" new"}`,
		`{"sshsail_tool":"link_note_host","title":"N"}`,
		`{"sshsail_tool":"unlink_note_host","title":"N","host":"dev","group":"x"}`,
		`{"sshsail_tool":"list_notes","content":"x"}`,
	} {
		if _, err := parseAssistantCall(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}
