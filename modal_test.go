package main

import (
	"testing"

	"github.com/zatxm/fego/v26/ui"
)

func TestDialogBackgroundUsesRaisedSurfaceInDarkTheme(t *testing.T) {
	for _, tc := range []struct {
		theme string
		want  ui.Color
	}{
		{"dark", ui.Dark.Raised},
		{"light", ui.Light.Background},
	} {
		t.Run(tc.theme, func(t *testing.T) {
			a := &workspace{cfg: Settings{Theme: tc.theme}}
			a.build()
			host := ui.NewDocumentTester(a.doc, 1120, 720)
			defer host.Close()

			panel := ui.Dialog("Dialog", ui.Box().Height(48)).Width(340)
			a.showDialog(panel, nil)
			snapshot := host.Snapshot()
			r := panel.Bounds()
			if got := snapshot.RGBAAt(int(r.X+14), int(r.Y+r.H/2)); got != tc.want {
				t.Fatalf("dialog background = %v, want %v", got, tc.want)
			}
		})
	}
}
