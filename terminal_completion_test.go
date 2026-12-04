package main

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

type completionTestLink struct{ bytes.Buffer }

func (l *completionTestLink) send(p []byte) bool { _, _ = l.Write(p); return true }
func (*completionTestLink) close()               {}
func (*completionTestLink) resize(int, int)      {}

func TestTerminalCompletionKeys(t *testing.T) {
	oldDir := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = oldDir })
	a := &workspace{completionLayer: ui.Box().Hidden(true), status: ui.Text(""), actions: ui.Row()}
	session := &tab{}
	link := &completionTestLink{}
	terminal := &terminalTab{a: a, tab: session, link: link, panel: ui.Box().Fill(), screen: term.New(80, 24, 0), held: make(map[string]bool)}
	session.term, a.active = terminal, session
	a.tabs = []*tab{session}
	a.doc = ui.View(ui.Stack(terminal.panel, a.completionLayer).AlignItems(ui.End).Fill())
	tester := ui.NewDocumentTester(a.doc, 900, 540)
	defer tester.Close()
	echo := func(s string) {
		terminal.screen.Write([]byte(s))
		terminal.completionOutput()
	}
	typeText := func(s string) {
		terminal.handle(fego.Event{Kind: fego.Text, Text: s})
		echo(s)
	}
	key := func(k string, alt bool) {
		terminal.handle(fego.Event{Kind: fego.KeyDown, Key: k, Alt: alt})
		terminal.handle(fego.Event{Kind: fego.KeyUp, Key: k, Alt: alt})
	}

	echo("user@host:~$ ")
	typeText("su")
	if terminal.completion != nil {
		t.Fatal("completion is enabled by default")
	}
	echo("\r\nuser@host:~$ ")
	toggle := fego.Event{Kind: fego.KeyDown, Key: "Space", Control: true, Shift: true}
	if !a.handleShortcut(toggle) || !a.handleShortcut(toggle) || !a.cfg.Terminal.Completion {
		t.Fatal("toggle did not enable completion or flipped back while held")
	}
	if a.status.Text() != "" {
		t.Fatal("enabling completion should not show a notice")
	}
	release := toggle
	release.Kind = fego.KeyUp
	a.handleShortcut(release)
	if persisted, err := loadSettings(); err != nil || !persisted.Terminal.Completion {
		t.Fatalf("completion setting was not saved: %v", err)
	}
	link.Reset()
	typeText("su")
	if s := terminal.completion; !s.visible() || s.ghost != "do" || a.completionOwner != terminal {
		t.Fatalf("expected an inline sudo suggestion and popup, got %+v", s)
	}
	tester.Step()
	if bounds := a.completionCard.Bounds(); bounds.W <= 0 || bounds.Y <= 0 || bounds.X <= 0 {
		t.Fatalf("candidate popup was not positioned below the cursor: %v", bounds)
	}
	key("Enter", false)
	if got := link.String(); got != "sudo" {
		t.Fatalf("completion wrote %q, want sudo without Enter", got)
	}
	echo("do")
	typeText(" ap")
	key("ArrowRight", true)
	if got := link.String(); got != "sudo apt" {
		t.Fatalf("next-word completion wrote %q, want sudo apt", got)
	}
	echo("t")
	key("ArrowDown", false)
	key("End", false)
	if s := terminal.completion; s.selected != len(s.items)-1 {
		t.Fatal("End did not navigate to the last suggestion")
	}
	key("Home", false)
	key("Enter", false)
	if got := link.String(); got != "sudo apt update" {
		t.Fatalf("apt completion wrote %q", got)
	}
	echo(" update")
	key("Enter", false)
	if got := link.String(); got != "sudo apt update\r" || !terminal.completion.sudo {
		t.Fatalf("explicit execution wrote %q, sudo=%v", got, terminal.completion.sudo)
	}
	link.Reset()
	terminal.shellBusy = false
	echo("\r\nuser@host:~$ ")
	typeText("git st")
	key("Tab", false)
	if got := link.String(); got != "git st\t" || terminal.completion.visible() {
		t.Fatalf("Tab did not pass through: %q", got)
	}
	if !slices.ContainsFunc(completeCommand("rg", []string{"rg", "rg-test"}), func(c commandCandidate) bool { return c.text == "rg-test" }) {
		t.Fatal("PATH candidate was not offered")
	}
	a.handleShortcut(toggle)
	a.handleShortcut(release)
	if a.cfg.Terminal.Completion || terminal.completion != nil {
		t.Fatal("the same shortcut did not turn completion off")
	}
	if a.status.Text() != "" {
		t.Fatal("disabling completion should not show a notice")
	}
}

func TestCompletionResumesAfterErasingCommand(t *testing.T) {
	for _, test := range []struct{ name, erase string }{
		{"erase to end of line", "\b\b\b\x1b[K"},
		{"overwrite with spaces", "\b\b\b   \b\b\b"},
		{"colored erase to end of line", "\b\b\b\x1b[44m\x1b[K\x1b[0m"},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := &workspace{completionLayer: ui.Box().Hidden(true)}
			a.doc = ui.View(a.completionLayer)
			a.cfg.Terminal.Completion = true
			session := &tab{}
			terminal := &terminalTab{a: a, tab: session, link: &completionTestLink{}, panel: ui.Box(),
				screen: term.New(80, 24, 0), held: make(map[string]bool)}
			session.term, a.active = terminal, session
			echo := func(text string) {
				terminal.screen.Write([]byte(text))
				terminal.completionOutput()
			}
			typeText := func(text string) {
				terminal.handle(fego.Event{Kind: fego.Text, Text: text})
				echo(text)
			}
			echo("user@host:~$ ")
			typeText("sud")
			if !terminal.completion.visible() {
				t.Fatal("missing suggestion before editing")
			}
			echo("\b")
			if terminal.completion.visible() {
				t.Fatal("showed a suggestion before the end of the command")
			}
			echo("\x1b[C")
			terminal.handle(fego.Event{Kind: fego.KeyDown, Key: "u", Control: true})
			echo(test.erase)
			if terminal.completion.visible() {
				t.Fatal("showed a suggestion for an empty command")
			}
			typeText("gi")
			if s := terminal.completion; !s.visible() || s.items[0].text != "git" {
				t.Fatal("missing Git suggestion after clearing the previous command")
			}
		})
	}
}

func TestCompletionPasswordScope(t *testing.T) {
	ref := strings.Repeat("A", 26)
	other := strings.Repeat("B", 26)
	a := &workspace{completionLayer: ui.Box().Hidden(true)}
	a.doc = ui.View(a.completionLayer)
	a.cfg.Terminal.Completion = true
	a.cfg.Credentials = []sharedCredential{{ID: "host", Name: "Host password", User: "alice", Secret: ref},
		{ID: "other", Name: "Other password", User: "bob", Secret: other}}
	p := &Profile{Name: "host", User: "alice", Address: "localhost", Protocol: "SSH", Credential: "host"}
	tab := &tab{profile: p}
	s := &terminalCompletion{}
	terminal := &terminalTab{a: a, tab: tab, completion: s, screen: term.New(80, 24, 0), panel: ui.Box(), link: &completionTestLink{}, shellBusy: true}
	a.active = tab
	terminal.screen.Write([]byte("[sudo: 验证] 密码： "))
	terminal.completionOutput()
	if s.visible() {
		t.Fatal("offered a password without a user-submitted sudo command")
	}
	s.sudo = true
	terminal.completionOutput()
	if len(s.passwords) != 1 || s.passwords[0].ref != ref {
		t.Fatalf("password candidates = %v", s.passwords)
	}
	if !terminal.completionKey(fego.Event{Kind: fego.KeyDown, Key: "Escape"}) || s.visible() {
		t.Fatal("Escape did not close the password list")
	}
	terminal.completionOutput()
	if s.visible() {
		t.Fatal("dismissed password list reopened on repeated output")
	}
}

func TestLocalSudoPasswordAfterCommandInput(t *testing.T) {
	for _, mode := range []string{"completed", "pasted"} {
		t.Run(mode, func(t *testing.T) {
			a := &workspace{completionLayer: ui.Box().Hidden(true), status: ui.Text(""), actions: ui.Row()}
			a.doc = ui.View(a.completionLayer)
			a.cfg.Terminal.Completion = true
			ref := strings.Repeat("A", 26)
			a.cfg.Credentials = []sharedCredential{{Name: "Local sudo", User: "tester", Secret: ref}}
			session := &tab{}
			link := &lineLink{ctx: context.Background(), input: make(chan []byte, 8), passwordReady: func() bool { return true }}
			terminal := &terminalTab{a: a, tab: session, link: link, panel: ui.Box(), screen: term.New(80, 24, 0), held: make(map[string]bool)}
			session.term, a.active = terminal, session
			echo := func(text string) {
				pasteBefore := terminal.screen.Modes().BracketedPaste
				terminal.screen.Write([]byte(text))
				terminal.noteOutput([]byte(text), pasteBefore)
				terminal.completionOutput()
			}
			enter := func() {
				terminal.handle(fego.Event{Kind: fego.KeyDown, Key: "Enter"})
				terminal.handle(fego.Event{Kind: fego.KeyUp, Key: "Enter"})
			}
			echo("\x1b[?2004huser@host:~$ ")
			switch mode {
			case "completed":
				terminal.send([]byte("sudo apt upd"))
				echo("sudo apt upd")
				enter()
				echo("ate")
			case "pasted":
				terminal.send(term.EncodePaste("sudo apt update", true))
				echo("\x1b[7msudo apt update\x1b[27m")
			}
			enter()
			echo("\x1b[?2004l\r\n[sudo: 验证] 密码： ")
			passwords := terminal.completion.passwords
			if a.completionOwner != terminal || len(passwords) != 1 || passwords[0].ref != ref {
				t.Fatalf("no local sudo password candidate after %s command", mode)
			}
		})
	}
}

func TestLocalSudoPasswordWithoutTrackedCommand(t *testing.T) {
	for _, verified := range []bool{false, true} {
		a := &workspace{completionLayer: ui.Box().Hidden(true)}
		a.cfg.Terminal.Completion = true
		a.cfg.Credentials = []sharedCredential{{Name: "Local sudo", User: "tester", Secret: strings.Repeat("A", 26)}}
		session := &tab{}
		terminal := &terminalTab{a: a, tab: session, panel: ui.Box().Fill(), screen: term.New(80, 24, 0),
			link: &lineLink{passwordReady: func() bool { return verified }}}
		session.term, a.active = terminal, session
		a.doc = ui.View(ui.Stack(terminal.panel, a.completionLayer).AlignItems(ui.End).Fill())
		host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 900, Height: 540, Scale: 1}}
		view := a.doc.Mount(host)
		defer view.Close()
		view.Event(fego.Event{Kind: fego.Paint})

		terminal.screen.Write([]byte("user@host:~$ sudo apt update\r\n[sudo: 验证] 密"))
		terminal.completionOutput()
		if a.completionOwner != nil {
			t.Fatal("showed candidates for an incomplete prompt")
		}
		terminal.screen.Write([]byte("码: "))
		terminal.completionOutput()
		view.Event(fego.Event{Kind: fego.Paint})
		if shown := a.completionOwner == terminal && !host.node("已保存的密码").Bounds.Empty(); shown != verified {
			t.Fatalf("password popup visible=%v for verified=%v", shown, verified)
		}
		if verified {
			terminal.completionKey(fego.Event{Kind: fego.KeyDown, Key: "Escape"})
			terminal.completionOutput()
			if a.completionOwner != nil {
				t.Fatal("the dismissed popup reopened on the same prompt")
			}
		}
	}
}

func TestCommonCommandCandidates(t *testing.T) {
	for query, want := range map[string]string{
		"sudo apt auto":           "sudo apt autoremove",
		"git clone --dep":         "git clone --depth",
		"docker compose up --b":   "docker compose up --build",
		"systemctl daemon-":       "systemctl daemon-reload",
		"kubectl get pods --all-": "kubectl get pods --all-namespaces",
		"curl https://example -":  "curl https://example --connect-timeout",
		"Get-Content -Ta":         "Get-Content -Tail",
		"find /tmp -max":          "find /tmp -maxdepth",
		"npm run te":              "npm run test",
		"python3 -m ve":           "python3 -m venv",
	} {
		got := completeCommand(query, nil)
		if !slices.ContainsFunc(got, func(c commandCandidate) bool { return c.text == want }) {
			t.Errorf("completion for %q omitted %q", query, want)
		}
	}
}

func TestLocalTitleUsesDirectoryThenCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, "web", "www", "yzadmin")
	args := append([]string{"npm run dev"}, make([]string, 250)...)
	cmd := commandTitle(args)
	if cmd != "npm run dev" {
		t.Fatalf("command title = %q", cmd)
	}
	a := &workspace{}
	tab := &tab{}
	terminal := &terminalTab{a: a, tab: tab, screen: term.New(80, 24, 0), customTitle: "Pinned"}
	tab.term = terminal
	terminal.updateLocalTitle(dir, cmd)
	if tab.title != "~/web/www/yzadmin — npm run dev" || tab.displayTitle() != "Pinned" {
		t.Fatalf("generated title %q, custom title %q", tab.title, tab.displayTitle())
	}
	title := commandTitle([]string{"npm", strings.Repeat("字", 200)})
	if !utf8.ValidString(title) || !strings.HasSuffix(title, "…") || len(title) > 131 {
		t.Fatalf("long title = %q", title)
	}
}
