package main

import (
	"bytes"
	"slices"
	"testing"
	"time"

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
