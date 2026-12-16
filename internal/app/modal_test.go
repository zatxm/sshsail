package app

import (
	"testing"

	"github.com/zatxm/fego/v26/ui"
)

func TestDialogBackgroundUsesRaisedSurfaceInDarkTheme(t *testing.T) {
	for _, preset := range appThemes {
		t.Run(preset.id, func(t *testing.T) {
			want := preset.colors.Background
			if darkColor(want) {
				want = preset.colors.Raised
			}
			a := &workspace{cfg: Settings{Theme: preset.id}}
			a.build()
			host := ui.NewDocumentTester(a.doc, 1120, 720)
			defer host.Close()

			panel := ui.Dialog("Dialog", ui.Box().Height(48)).Width(340)
			a.showDialog(panel, nil)
			snapshot := host.Snapshot()
			r := panel.Bounds()
			if got := snapshot.RGBAAt(int(r.X+14), int(r.Y+r.H/2)); got != want {
				t.Fatalf("dialog background = %v, want %v", got, want)
			}
		})
	}
}
