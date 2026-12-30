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

			shade := preset.colors.DialogBackdrop
			if shade.A == 0 || shade.A >= 128 {
				t.Fatalf("expected a light, fixed dialog backdrop, got %v", shade)
			}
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

func TestNestedDialogBackdrop(t *testing.T) {
	a := &workspace{cfg: Settings{Theme: "warm-paper"}}
	a.build()
	a.titleBar.Children(ui.Box().Height(titleBarHeight)).Hidden(false)
	h := ui.NewDocumentTester(a.doc, 1120, 720)
	defer h.Close()
	original := h.Snapshot().RGBAAt(100, 200)
	parent := ui.Dialog("Parent", ui.Text("Body")).Width(400)
	a.showDialog(parent, nil)
	dim := h.Snapshot().RGBAAt(100, 200)
	before := parent.Bounds()
	a.showDialog(ui.Dialog("Child", ui.Text("Body")).Width(260), nil)
	if dim == original || h.Snapshot().RGBAAt(100, 200) != dim {
		t.Fatal("nested dialog should keep a single backdrop")
	}
	if got := parent.Bounds(); got != before {
		t.Fatalf("parent moved behind child: %v to %v", before, got)
	}
	a.doc.CloseDialog()
	if h.Snapshot().RGBAAt(100, 200) != dim || a.currentDialog() != parent {
		t.Fatal("returning to parent should keep its backdrop")
	}
	a.doc.CloseDialog()
	if h.Snapshot().RGBAAt(100, 200) != original {
		t.Fatal("closing the last dialog should clear the backdrop")
	}
}
