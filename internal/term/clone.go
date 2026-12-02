package term

import (
	"maps"
	"slices"
)

// Clone snapshots the emulator state for Mosh. Each snapshot owns its mutable
// data and starts without callbacks or temporary drawing buffers.
func (t *Terminal) Clone() *Terminal {
	cloned := *t
	cloned.main = cloneScreen(t.main)
	cloned.alt = cloneScreen(t.alt)
	cloned.scr = &cloned.main
	if cloned.onAlt {
		cloned.scr = &cloned.alt
	}
	cloned.hist = cloneRows(t.hist)
	cloned.promptSaved = cloneRows(t.promptSaved)
	cloned.histSpare = nil
	cloned.tabs = slices.Clone(t.tabs)
	cloned.hyperlinks = slices.Clone(t.hyperlinks)
	cloned.hyperlinkByTarget = maps.Clone(t.hyperlinkByTarget)
	cloned.kittyNotes = slices.Clone(t.kittyNotes)
	for i, note := range t.kittyNotes {
		cloned.kittyNotes[i].title = slices.Clone(note.title)
		cloned.kittyNotes[i].body = slices.Clone(note.body)
	}
	cloned.runBuf = nil
	cloned.reflow = reflow{}
	cloned.parser.osc = slices.Clone(t.parser.osc)
	cloned.parser.scratch = nil
	cloned.detachCallbacks()
	return &cloned
}

func cloneScreen(s screen) screen {
	s.lines = cloneRows(s.lines)
	s.kittyStack = slices.Clone(s.kittyStack)
	return s
}

func cloneRows(rows []*line) []*line {
	cloned := slices.Clone(rows)
	for i, source := range rows {
		if source == nil {
			continue
		}
		row := *source
		row.cells = slices.Clone(source.cells)
		row.marks = slices.Clone(source.marks)
		if source.hyperlinks != nil {
			links := slices.Clone(*source.hyperlinks)
			row.hyperlinks = &links
		}
		cloned[i] = &row
	}
	return cloned
}

func (t *Terminal) detachCallbacks() {
	t.replyFn = nil
	t.clipboardFn = nil
	t.notifyFn = nil
	t.bellFn = nil
	t.cwdFn = nil
	t.cwdReportFn = nil
	t.promptReadyFn = nil
	t.promptStartFn = nil
	t.inputEnvironmentFn = nil
	t.homeDirectoryFn = nil
	t.commandStartFn = nil
	t.commandFinishedFn = nil
	t.syncFn = nil
	t.clock = nil
}
