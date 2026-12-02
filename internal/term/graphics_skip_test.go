package term

import (
	"bytes"
	"testing"
)

func TestUnsupportedGraphicsStreamStaysBounded(t *testing.T) {
	data := bytes.Repeat([]byte("A"), 128<<10)
	for _, start := range []string{"\x1bPq", "\x1b_G", "\x1b]1337;File="} {
		screen := New(20, 1, 0)
		screen.Write([]byte(start))
		for range 16 {
			screen.Write(data)
		}
		screen.Write([]byte("\x1b\\OK"))
		if screen.Text() != "OK" || len(screen.osc) > maxOSC || cap(screen.osc) > 2*maxOSC {
			t.Fatalf("sequence %q: retained %d bytes, screen %q", start, cap(screen.osc), screen.Text())
		}
	}
}
