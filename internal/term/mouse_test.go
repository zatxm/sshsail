package term

import (
	"bytes"
	"testing"
)

func TestMouseTrackingAndWireEncoding(t *testing.T) {
	event := MouseEvent{Kind: MouseRelease, Button: MouseButtonRight, Column: 7, Row: 9, Modifiers: MouseModifierControl}
	prefix := []byte("terminal")
	for _, example := range []struct {
		mode     MouseMode
		encoding MouseEncoding
		suffix   string
	}{
		{MouseX10, MouseEncodingSGR, ""},
		{MouseButton, MouseEncodingSGR, "\x1b[<18;8;10m"},
		{MouseButton, MouseEncodingURXVT, "\x1b[51;8;10M"},
		{MouseButton, MouseEncodingX10, "\x1b[M3(*"},
		{MouseButton, MouseEncodingUTF8, "\x1b[M3(*"},
	} {
		got, sent := AppendMouse(bytes.Clone(prefix), Modes{Mouse: example.mode, MouseEncoding: example.encoding}, event)
		if sent != (example.suffix != "") || string(got) != string(prefix)+example.suffix {
			t.Fatalf("mode %d, encoding %d: %q, sent %v", example.mode, example.encoding, got, sent)
		}
	}
	event.Kind, event.Button, event.Modifiers = MouseMotion, MouseButtonNone, 0
	if _, sent := AppendMouse(nil, Modes{Mouse: MouseDrag, MouseEncoding: MouseEncodingSGR}, event); sent {
		t.Fatal("drag tracking emitted motion without a button")
	}
	if payload, sent := AppendMouse(nil, Modes{Mouse: MouseAny, MouseEncoding: MouseEncodingSGR}, event); !sent || string(payload) != "\x1b[<35;8;10M" {
		t.Fatalf("all-motion tracking: %q", payload)
	}
}
