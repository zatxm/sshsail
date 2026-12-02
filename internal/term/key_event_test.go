package term

import "testing"

func TestComposedInputAcrossKeyModes(t *testing.T) {
	e := KeyEvent{Text: "k", Typed: "你好"}
	if s := string(EncodeKeyEvent(e, 0, false)); s != "你好" {
		t.Fatalf("IME text: %q", s)
	}
	if s := string(EncodeKeyEvent(e, reportAll|reportText, false)); s != "\x1b[107;1;20320:22909u" {
		t.Fatalf("reported text: %q", s)
	}
	e.Release = true
	if s := string(EncodeKeyEvent(e, reportAll|reportText|reportEvent, false)); s != "\x1b[107;1:3u" {
		t.Fatalf("release: %q", s)
	}
	if p := string(EncodePaste("甲\r\n乙\x1b[201~", true)); p != "\x1b[200~甲\r乙[201~\x1b[201~" {
		t.Fatalf("bracketed paste: %q", p)
	}
}
