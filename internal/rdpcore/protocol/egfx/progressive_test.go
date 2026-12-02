package egfx

import (
	"image"
	"log/slog"
	"testing"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rfx"
)

func TestProgressiveDamageMergesNeighborsWithoutPaintingAcrossGaps(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	h.inFrame = true
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) {})
	surface := &Surface{Width: 256, Height: 64, Data: make([]byte, 256*64*4)}
	raster := make([]byte, 64*64*4)
	for i := 0; i < len(raster); i += 4 {
		raster[i], raster[i+3] = 99, 255
	}
	bounds := image.Rect(0, 0, 256, 64)
	for _, x := range []int{0, 64, 192} {
		h.copyProgressiveTile(1, surface, bounds, 256*4, [][4]uint16{{20, 8, 252, 48}},
			rfx.DecodedTile{X: x, Data: raster})
	}
	if len(h.frameDirtyRects) != 2 ||
		h.frameDirtyRects[0] != (dirtyRect{1, 20, 8, 128, 48}) ||
		h.frameDirtyRects[1] != (dirtyRect{1, 192, 8, 252, 48}) {
		t.Fatalf("damage %v includes a gap or misses the clipped coordinates", h.frameDirtyRects)
	}
	for _, sample := range []struct {
		x, y int
		want byte
	}{{19, 8, 0}, {64, 8, 99}, {130, 8, 0}, {200, 47, 99}, {200, 48, 0}} {
		if got := surface.Data[(sample.y*256+sample.x)*4]; got != sample.want {
			t.Errorf("pixel (%d,%d)=%d, want %d", sample.x, sample.y, got, sample.want)
		}
	}
}
