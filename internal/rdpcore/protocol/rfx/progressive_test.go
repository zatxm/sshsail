package rfx

import (
	"bytes"
	"log/slog"
	"os"
	"testing"
)

// The fixture is a synthetic 64×64 tile encoded with xrdp's librfxcodec.
// It contains an absolute frame, a changed square, a zero delta, and a new
// absolute frame. The interior RGB samples were decoded independently by FreeRDP.
func TestSimpleTileDifferences(t *testing.T) {
	wire, err := os.ReadFile("testdata/menu-update.rfx")
	if err != nil {
		t.Fatal(err)
	}
	regions, err := NewDecoder(slog.New(slog.DiscardHandler)).Decode(wire, 7)
	if err != nil || len(regions) != 4 {
		t.Fatalf("decoded %d regions, err=%v", len(regions), err)
	}
	background := [][3]byte{{33, 77, 98}, {33, 77, 98}, {33, 77, 98}, {61, 105, 126}}
	center := [][3]byte{{32, 77, 98}, {175, 220, 241}, {175, 220, 241}, {61, 105, 126}}
	for i, region := range regions {
		if len(region.Tiles) != 1 {
			t.Fatalf("frame %d decoded %d tiles", i, len(region.Tiles))
		}
		pixels := region.Tiles[0].Data
		defer region.Tiles[0].Release()
		for offset, want := range map[int][3]byte{0: background[i], 4 * (32*64 + 32): center[i]} {
			for ch, value := range want {
				d := int(pixels[offset+ch]) - int(value)
				if d < -1 || d > 1 {
					t.Errorf("frame %d at byte %d: RGB %v, want %v", i, offset, pixels[offset:offset+3], want)
					break
				}
			}
		}
	}
	if !bytes.Equal(regions[1].Tiles[0].Data, regions[2].Tiles[0].Data) {
		t.Error("unchanged update altered the tile")
	}
}

func TestRefinementRollbackAndRasterOwnership(t *testing.T) {
	base := [][10]uint8{{6, 6, 6, 6, 6, 6, 6, 6, 6, 6}}
	qualities := [][3][10]uint8{{{1}, {1}, {1}}}
	first := make([]byte, 17)
	job, ok := parseProgressiveTile(blockTileFirst, first, base, qualities)
	if !ok {
		t.Fatal("FIRST rejected")
	}
	context := &contextState{tiles: make(map[[2]int]*tileCoeffs)}
	tc := context.createTile(job.key)
	job.tc = tc
	var worker tileWorkBuf
	initWorkBuf(&worker)
	initial, ok := worker.decode(&job)
	if !ok {
		t.Fatal("FIRST not decoded")
	}
	defer initial.Release()
	oldPixels := bytes.Clone(initial.Data)

	// Reduce LL3 by one bit. The luma stream adds 32 to all 64 LL3
	// coefficients. Chroma Blue and Red encode zero for all of their LL3.
	refinement := make([]byte, 20+3*8)
	refinement[7] = 0xff
	for _, offset := range []int{10, 14, 18} {
		refinement[offset] = 8
	}
	for i := range 8 {
		refinement[20+i] = 0xff
	}

	if _, ok := parseProgressiveTile(blockTileUpgr, refinement[:len(refinement)-1], base, qualities); ok {
		t.Fatal("truncated component accepted")
	}
	bad := append(bytes.Clone(refinement[:20]), refinement[20:36]...)
	bad[18] = 0
	truncated, ok := parseProgressiveTile(blockTileUpgr, bad, base, qualities)
	if !ok {
		t.Fatal("framing should accept a missing bitstream with a zero length")
	}
	truncated.tc = tc
	if _, ok := worker.decode(&truncated); ok || tc.planes[0].coeff[offLL3] != 0 || tc.planes[0].precision[0] != 7 {
		t.Fatal("failed refinement modified previously decoded coefficients")
	}

	upgrade, ok := parseProgressiveTile(blockTileUpgr, refinement, base, qualities)
	if !ok {
		t.Fatal("valid refinement rejected")
	}
	upgrade.tc = tc
	refined, ok := worker.decode(&upgrade)
	if !ok {
		t.Fatal("refinement not decoded")
	}
	if tc.planes[0].coeff[offLL3] != 32 || tc.planes[0].precision[0] != 6 ||
		!bytes.Equal(initial.Data, oldPixels) || bytes.Equal(refined.Data, oldPixels) {
		t.Fatal("refinement lost the old raster or applied the wrong coefficients")
	}
	pixels := tc.pixels
	refined.Release()
	repaint, ok := worker.decode(&upgrade)
	if !ok || tc.pixels != pixels {
		t.Fatal("released, cached raster should be reused")
	}
	repaint.Release()
}

func TestRefinementRunAcrossBands(t *testing.T) {
	// 10 1 00 encodes -3 at two bits of precision. Then 1 0 encodes
	// +1 at one bit. The capped unary run must leave the second flag intact.
	r := refinementRuns{bits: bitReader{data: []byte{0xa4}}, parameter: 8}
	first, firstOK := r.next(2)
	second, secondOK := r.next(1)
	if !firstOK || !secondOK || first != -3 || second != 1 || r.bits.remaining() != 1 {
		t.Fatalf("decoded %d (ok=%v), %d (ok=%v), remaining %d", first, firstOK, second, secondOK, r.bits.remaining())
	}
}

func TestRefinementAppliesRawMagnitudeToStoredSign(t *testing.T) {
	ctx := &contextState{tiles: make(map[[2]int]*tileCoeffs)}
	tc := ctx.createTile([2]int{})
	job := tileJob{tc: tc, upgrade: true, lengths: [6]uint16{1, 8}}
	for i := range tc.planes {
		for band := range job.precision[i] {
			job.precision[i][band] = 6
		}
		tc.planes[i].precision = job.precision[i]
	}
	plane := &tc.planes[0]
	plane.precision[3] = 7 // HH3
	for i := 1; i < 64; i++ {
		plane.sign[offHH3+i] = 1
	}
	plane.sign[offHH3+1] = -1
	// One previously zero sample consumes an SRL value of +1. The other
	// 63 samples consume a RAW magnitude of one with their original sign.
	job.payload = []byte{0x80, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xfe}
	var work tileWorkBuf
	initWorkBuf(&work)
	if !work.refine(&job) {
		t.Fatal("valid SRL/raw sequence rejected")
	}
	if got := plane.coeff[offHH3:][:3]; got[0] != 32 || got[1] != -32 || got[2] != 32 || plane.sign[offHH3] != 1 {
		t.Fatalf("coefficients %v, sign %d", got, plane.sign[offHH3])
	}
}
