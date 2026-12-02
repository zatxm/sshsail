package main

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestSessionNoteReadingWrapPreservesSource(t *testing.T) {
	source := strings.Repeat("中英 mixed ", 20) + "/" + strings.Repeat("url-part", 30) + "\n\n" + strings.Repeat("连续中文", 25)
	width := float32(22)
	measure := func(s string) float32 { return float32(utf8.RuneCountInString(s)) }
	display, breaks := wrapNoteForDisplay(source, width, measure)
	if len(breaks) < 5 {
		t.Fatal("expected visual line breaks")
	}
	for line := range strings.SplitSeq(display, "\n") {
		if measure(line) > width {
			t.Fatalf("line still exceeds width: %q", line)
		}
	}
	total := utf8.RuneCountInString(display)
	lo, hi := breaks[0]-2, breaks[len(breaks)-1]+2
	r := noteReader{display: display, breaks: breaks}
	r.selection = fego.AccessNode{Value: display, Focused: true, SelectionEnd: total}
	if got := r.copySelection(display); got != source {
		t.Fatalf("copied note changed: %q", got)
	}
	r.selection.SelectionStart, r.selection.SelectionEnd = lo, hi
	if got := r.copySelection(string([]rune(display)[lo:hi])); got != string([]rune(source)[lo:hi-len(breaks)]) {
		t.Fatalf("partial selection changed: %q", got)
	}
}

func TestSessionNoteWrapFollowsPanelWidth(t *testing.T) {
	body := strings.Repeat("一段很长的中文说明 and an English explanation ", 9) + strings.Repeat("/longfilepath", 22)
	a := &workspace{}
	a.build()
	a.notes = &notesView{a: a, file: filepath.Join(t.TempDir(), "notes.json"), lib: noteLibrary{
		Notes: []libraryNote{{ID: "note", Title: "A note", Body: body, LocalTerminal: true}},
	}}
	a.active = &tab{term: &terminalTab{}}
	a.noteOwner = a.active
	a.notes.openSessionNote("note")
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1100, Height: 650, Scale: 1}}
	view := a.doc.Mount(host)
	a.view = view
	defer view.Close()
	frame := func() {
		view.Event(fego.Event{Kind: fego.Paint})
		a.applySessionNoteWrap()
		view.Event(fego.Event{Kind: fego.Paint})
	}
	frame()
	f := a.notes.sessionDetail
	want := f.reader.display
	wrapped := strings.Count(want, "\n")
	if wrapped < 4 || f.body.Text() != want || f.body.Bounds().W < a.noteLayer.Bounds().W-60 || f.reader.width != f.body.Bounds().W-32 {
		t.Fatalf("reader did not lay out: %d newlines at %.0f px", wrapped, f.body.Bounds().W)
	}
	a.noteLayer.Width(210)
	frame()
	if f.body.Text() == want || strings.Count(f.body.Text(), "\n") <= wrapped {
		t.Fatal("reducing the panel width did not reflow the text")
	}
	pencil := host.node("修改正文")
	view.Event(fego.Event{Kind: fego.AccessAction, AccessID: pencil.ID, Action: "press"})
	frame()
	if got := host.node("笔记内容").Value; got != body {
		t.Fatal("editor received the display copy")
	}
	if !a.notes.finishSessionEdit() {
		t.Fatal("could not exit editing")
	}
	frame()
	if f.body.Text() != f.reader.display || f.body.Text() == body {
		t.Fatal("reader did not restore visual wrapping")
	}
}
