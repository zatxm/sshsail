//go:build linux && !android && (amd64 || arm64)

package audio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestALSANullPlayback(t *testing.T) {
	// Direct the real ALSA stream to its memory sink, independent of desktop
	// audio and of whether this machine has physical speakers.
	cfg := filepath.Join(t.TempDir(), "asound.conf")
	if err := os.WriteFile(cfg, []byte("pcm.!default { type null }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALSA_CONFIG_PATH", cfg)
	for _, channels := range []int{1, 2} {
		out, err := Open(Format{48000, channels})
		if err != nil {
			t.Fatal(err)
		}
		p := make([]byte, 4800*channels*2)
		n, err := out.Write(p)
		out.Close()
		if n != len(p) || err != nil {
			t.Fatalf("device wrote %d of %d bytes: %v", n, len(p), err)
		}
	}
}
