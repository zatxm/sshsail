package vnc

import (
	"github.com/zatxm/sshsail/internal/desktop"
	"testing"
)

func TestWindowInputToRFB(t *testing.T) {
	for _, example := range []struct {
		event desktop.KeyEvent
		want  uint32
	}{
		{desktop.KeyEvent{Key: desktop.KeyF12}, 0xffc9},
		{desktop.KeyEvent{Key: desktop.KeyLeft}, 0xff51},
		{desktop.KeyEvent{Rune: 'e', Typed: 'é'}, 0xe9},
		{desktop.KeyEvent{Rune: '航'}, 0x0100822a},
		{desktop.KeyEvent{Rune: 0x1b}, 0},
	} {
		if got := keysymFor(example.event); got != example.want {
			t.Errorf("%+v = %#x, want %#x", example.event, got, example.want)
		}
	}
}
