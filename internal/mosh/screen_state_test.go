package mosh

import (
	"bytes"
	"testing"

	"github.com/zatxm/sshsail/internal/term"
)

func TestSnapshotBranchesAndSideEffects(t *testing.T) {
	base := snapshot{grid: term.New(14, 4, 0)}
	apply := func(s snapshot, ops ...HostInstruction) snapshot {
		t.Helper()
		image, ok := s.advance(MarshalHostMessage(ops))
		if !ok {
			t.Fatal("valid update rejected")
		}
		return image
	}
	a := apply(base, HostInstruction{Hoststring: []byte("猫\a\x1b]52;c;eA==\a")})
	echo := apply(a, HostInstruction{EchoAckNum: 12})
	if echo.grid != a.grid || echo.echo != 12 || len(echo.render(a)) != 0 {
		t.Fatal("echo cloned or repainted the screen")
	}
	if a.bells != 1 || base.bells != 0 || a.clips["c"] != "x" || len(base.clips) != 0 {
		t.Fatal("shared side effects")
	}
	b := apply(a, HostInstruction{Width: 27}, HostInstruction{Hoststring: []byte("\x1b]52;c;\a")})
	if w, h := b.grid.Size(); w != 27 || h != 4 {
		t.Fatal(w, h)
	}
	if w, _ := a.grid.Size(); w != 14 || a.clips["c"] != "x" {
		t.Fatal("base overwritten")
	}
	if diff := b.render(a); !bytes.Contains(diff, []byte("\x1b]52;c;\a")) {
		t.Fatal("missing clipboard clear")
	}
	if _, ok := base.advance([]byte{10, 99}); ok {
		t.Fatal("accepted truncated revision")
	}
}
