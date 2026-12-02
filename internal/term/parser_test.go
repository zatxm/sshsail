package term

import (
	"strings"
	"testing"
)

func TestOperatingSystemCommandNeedsACompleteTerminator(t *testing.T) {
	screen := New(24, 2, 0)
	feed := func(input string) {
		for i := range len(input) {
			_, _ = screen.Write([]byte{input[i]})
		}
	}
	var writes []ClipboardWrite
	screen.SetClipboardWrite(func(write ClipboardWrite) { writes = append(writes, write) })
	feed("\x1b]2;原有\a\x1b]52;c;YWJj\x1b[0m")
	if len(writes) != 0 {
		t.Fatal("incomplete OSC wrote to the clipboard")
	}
	feed("\x1b]52;c;5rW3\x1b")
	if len(writes) != 0 {
		t.Fatal("OSC completed before its ST")
	}
	feed("\\")
	if len(writes) != 1 || writes[0].Text != "海" {
		t.Fatalf("writes: %+v", writes)
	}
	feed("\x1b]2;新标题\x1b\\\x1bP\"qignored\x1b\\完成")
	if screen.Title() != "新标题" || screen.Text() != "完成" {
		t.Fatalf("title %q, screen %q", screen.Title(), screen.Text())
	}
}

func TestPromptMarkersAndMetadataRequireTheSessionToken(t *testing.T) {
	screen := New(24, 2, 0)
	screen.SetPromptToken("nonce")
	ready, finished := 0, -1
	screen.SetPromptReady(func() { ready++ })
	screen.SetCommandFinished(func(s int) { finished = s })
	var actual string
	screen.SetHomeDirectory(func(home string) { actual = home })
	screen.Write([]byte("\x1b]133;B\a\x1b]133;D;0;sshsail=wrong\a\x1b]777;sshsail-home;wrong;/tmp\a"))
	if ready != 0 || finished != -1 || actual != "" {
		t.Fatal("untrusted shell integration marker delivered")
	}
	screen.Write([]byte("\x1b]133;B;sshsail=nonce\a\x1b]133;D;12;sshsail=nonce\a\x1b]777;sshsail-home;nonce;/home/test%20user\a"))
	if ready != 1 || finished != 12 || actual != "/home/test user" {
		t.Fatal(ready, finished, actual)
	}
}

func TestClonedNotificationStreamsStayIndependent(t *testing.T) {
	original := New(8, 2, 0)
	var left, right Notification
	original.SetNotify(func(n Notification) { left = n })
	original.Write([]byte("\x1b]99;i=1:d=0;first\a"))
	clone := original.Clone()
	clone.SetNotify(func(n Notification) { right = n })
	original.Write([]byte("\x1b]99;i=1:d=0;L\a"))
	clone.Write([]byte("\x1b]99;i=1:d=0;R\a"))
	original.Write([]byte("\x1b]99;i=1:d=1:p=body;original\a"))
	clone.Write([]byte("\x1b]99;i=1:d=1:p=body;clone\a"))
	if left.Title != "firstL" || right.Title != "firstR" || !strings.Contains(right.Body, "clone") {
		t.Fatal(left, right)
	}
}
