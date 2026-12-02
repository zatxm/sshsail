package mosh

import (
	"encoding/base64"
	"maps"
	"slices"

	"github.com/zatxm/sshsail/internal/term"
)

// Once indexed by an SSP state number, a snapshot is immutable. Echo-only
// updates can share the terminal and its clipboard instead of cloning a screen.
type snapshot struct {
	grid        *term.Terminal
	clips       map[string]string
	bells, echo uint64
}

func (base snapshot) advance(raw []byte) (snapshot, bool) {
	next := base
	dirtyClipboard := false
	edit := func() *term.Terminal {
		if next.grid == base.grid {
			next.grid = base.grid.Clone()
			next.grid.SetBell(func() { next.bells++ })
			next.grid.SetClipboardWrite(func(c term.ClipboardWrite) {
				if !dirtyClipboard {
					next.clips = maps.Clone(base.clips)
					if next.clips == nil {
						next.clips = map[string]string{}
					}
					dirtyClipboard = true
				}
				next.clips[c.Selection] = c.Text
			})
		}
		return next.grid
	}
	err := decodeActions(raw, func(a HostInstruction) {
		if a.EchoAckNum >= 0 {
			next.echo = max(next.echo, uint64(a.EchoAckNum))
		}
		if len(a.Hoststring) > 0 {
			edit().Write(a.Hoststring)
		}
		if a.Width > 0 || a.Height > 0 {
			w, h := next.grid.Size()
			if a.Width > 0 {
				w = int(a.Width)
			}
			if a.Height > 0 {
				h = int(a.Height)
			}
			edit().Resize(w, h)
		}
	})
	if next.grid != base.grid {
		// Drop closures referencing the base as soon as this revision is complete.
		next.grid.SetBell(nil)
		next.grid.SetClipboardWrite(nil)
	}
	return next, err == nil
}

func (s snapshot) render(old snapshot) []byte {
	if s.grid == old.grid {
		return nil
	}
	var vt []byte
	if old.bells != s.bells {
		vt = append(vt, 7)
	}
	for _, sel := range slices.Sorted(maps.Keys(s.clips)) {
		value := s.clips[sel]
		if v, ok := old.clips[sel]; ok && v == value {
			continue
		}
		vt = append(vt, "\x1b]52;"...)
		vt = append(vt, sel...)
		vt = base64.StdEncoding.AppendEncode(append(vt, ';'), []byte(value))
		vt = append(vt, 7)
	}
	frame := term.ScreenDiff(old.grid, s.grid)
	if len(vt) == 0 {
		return frame
	}
	return append(vt, frame...)
}
