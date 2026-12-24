package app

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// The foreground process is available locally. Across a PTY the shell can
// report OSC 133, readline can bracket its prompt, or a device can echo its prompt.
func (t *terminalTab) canSendSnippet() bool {
	return t != nil && t.link != nil && !t.ended && t.command == "" &&
		!t.shellBusy && !t.transfer.Active() && !t.screen.Modes().AltScreen
}

func (t *terminalTab) watchPrompt() {
	ready := func() { t.shellMarkers, t.shellBusy = true, false }
	t.screen.SetPromptStart(ready)
	t.screen.SetPromptReady(ready)
	t.screen.SetCommandStart(func() { t.shellMarkers, t.shellBusy = true, true })
	t.screen.SetCommandFinished(func(int) { ready() })
}

func (t *terminalTab) syncSendAction(wasReady bool) {
	if wasReady != t.canSendSnippet() && t.a != nil && t.active() {
		t.a.refreshActions()
	}
}

// Capture the prompt before the first character is echoed. Plain SSH shells
// and serial consoles need no remote process probe or injected shell script.
func (t *terminalTab) noteInput(input []byte) {
	if t.shellBusy || t.screen.Modes().AltScreen || len(input) == 0 {
		return
	}
	if !t.editingLine {
		cursor := t.screen.Cursor()
		if cursor.X > 0 {
			text, ok := t.screen.AppendCellText(nil, cursor.Y, 0, cursor.X)
			if ok {
				t.lastPrompt = strings.TrimRight(string(text), " ")
			}
		}
		t.editingLine = true
	}
	last := input[len(input)-1]
	if last == '\r' || last == '\n' {
		if t.transfer != nil {
			// X/YMODEM need the submitted command. Use the echoed line so
			// readline edits are respected and hidden input isn't recorded.
			if _, line, ok := t.completionLine(); ok {
				if cmd, ok := strings.CutPrefix(line, t.lastPrompt); ok {
					t.transfer.Command(cmd + strings.TrimRight(string(input), "\r\n"))
				}
			}
		}
		t.editingLine = false
		// Raw devices without command prompts may just consume lines of data.
		t.shellBusy = t.shellMarkers || t.lastPrompt != "" || t.screen.Modes().BracketedPaste
		t.promptAdvanced = false
	} else if last == 3 {
		t.editingLine = false
	}
}

func (t *terminalTab) noteOutput(data []byte, pasteBefore bool) {
	if t.shellMarkers || t.screen.Modes().AltScreen {
		return
	}
	paste := t.screen.Modes().BracketedPaste
	if paste != pasteBefore {
		t.shellBusy = !paste
		t.editingLine = false
		if !paste {
			t.promptAdvanced = false
		}
	}
	if !t.shellBusy || t.lastPrompt == "" {
		return
	}
	t.promptAdvanced = t.promptAdvanced || bytes.IndexByte(data, '\n') >= 0
	if !t.promptAdvanced {
		return
	}
	cursor := t.screen.Cursor()
	_, rows := t.screen.Size()
	if cursor.Y >= rows || cursor.X < 1 {
		return
	}
	cells := t.screen.Row(cursor.Y).Cells
	end := min(cursor.X, len(cells))
	for end > 0 && (cells[end-1].R == ' ' || cells[end-1].R == 0) {
		end--
	}
	if end == 0 {
		return
	}
	// Compare only plausible prompt lines; ordinary command output can be long.
	ending, _ := utf8.DecodeLastRuneInString(t.lastPrompt)
	if cells[end-1].R != ending {
		return
	}
	line, ok := t.screen.AppendCellText(nil, cursor.Y, 0, end)
	if !ok {
		return
	}
	prompt := string(line)
	if prompt == t.lastPrompt || (strings.ContainsRune("$#%>❯➜", cells[end-1].R) && end < cursor.X) {
		t.shellBusy = false
		t.lastPrompt = prompt
	}
}
