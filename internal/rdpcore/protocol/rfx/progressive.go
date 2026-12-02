package rfx

import (
	"log/slog"
	"sync"
)

const rasterBytes = tilePixels * 4

type tileRaster [rasterBytes]byte

var rasters = sync.Pool{New: func() any { return new(tileRaster) }}

type Region struct {
	Rects [][4]uint16 // left, top, right, bottom
	Tiles []DecodedTile
}

// DecodedTile is a read-only, top-down 64×64 RGBA tile.
type DecodedTile struct {
	X, Y  int
	Data  []byte
	owner *tileCoeffs
}

// Release returns a decoded tile after blitting. Its data must not be used
// after release. Releases and decoder calls are serialized by the caller.
func (t *DecodedTile) Release() {
	if t.owner == nil {
		return
	}
	pixels := (*tileRaster)(t.Data)
	if t.owner.pixels == pixels {
		t.owner.borrowed = false
	} else {
		rasters.Put(pixels)
	}
	t.owner, t.Data = nil, nil
}

type Decoder struct {
	log      *slog.Logger
	contexts map[uint32]*contextState
	workers  []tileWorkBuf
}

type contextState struct {
	tiles map[[2]int]*tileCoeffs
}

type componentState struct {
	coeff     []int16
	sign      []int8
	precision [10]uint8
}

type tileCoeffs struct {
	planes      [3]componentState
	pixels      *tileRaster
	extrapolate bool
	inBatch     bool
	borrowed    bool
}

type tileWorkBuf struct {
	planes       [3][]int16
	dwt          []int16
	upgradeSigns []int8
}

func initWorkBuf(w *tileWorkBuf) {
	workspace := make([]int16, 4*tilePixels)
	for i := range w.planes {
		w.planes[i] = workspace[i*tilePixels:][:tilePixels:tilePixels]
	}
	w.dwt = workspace[3*tilePixels:]
}

type tileJob struct {
	key         [2]int
	tc          *tileCoeffs
	precision   [3][10]uint8
	payload     []byte
	lengths     [6]uint16
	difference  bool
	extrapolate bool
	upgrade     bool
}

func NewDecoder(log *slog.Logger) *Decoder {
	if log == nil {
		log = slog.Default()
	}
	return &Decoder{log: log, contexts: make(map[uint32]*contextState)}
}

func (d *Decoder) ClearContext(id uint32) {
	delete(d.contexts, id)
}

// ClearAllContexts is for a fresh graphics channel. A display resize may
// continue using upgrades for the existing tile state.
func (d *Decoder) ClearAllContexts() {
	clear(d.contexts)
	d.workers = nil
}

// CachedTiles visits pixel tiles bordering the given rectangle. The data is
// borrowed for the duration of visit and remains owned by the decoder.
func (d *Decoder) CachedTiles(contextID uint32, left, top, right, bottom int, visit func(DecodedTile)) {
	ctx := d.contexts[contextID]
	if ctx == nil || left >= right || top >= bottom {
		return
	}
	for y := top / tileSize; y <= (bottom-1)/tileSize; y++ {
		for x := left / tileSize; x <= (right-1)/tileSize; x++ {
			if tc := ctx.tiles[[2]int{x, y}]; tc != nil && tc.pixels != nil {
				visit(DecodedTile{X: x * tileSize, Y: y * tileSize, Data: tc.pixels[:]})
			}
		}
	}
}

func (ctx *contextState) createTile(key [2]int) *tileCoeffs {
	tc := new(tileCoeffs)
	coeff := make([]int16, 3*tilePixels)
	sign := make([]int8, 3*tilePixels)
	for i := range tc.planes {
		offset := i * tilePixels
		tc.planes[i].coeff = coeff[offset:][:tilePixels:tilePixels]
		tc.planes[i].sign = sign[offset:][:tilePixels:tilePixels]
	}
	ctx.tiles[key] = tc
	return tc
}

type progressiveBand struct {
	offset, length int
	index          int
}

var symmetricBands = [...]progressiveBand{
	{offHL1, 1024, 7}, {offLH1, 1024, 8}, {offHH1, 1024, 9},
	{offHL2, 256, 4}, {offLH2, 256, 5}, {offHH2, 256, 6},
	{offHL3, 64, 1}, {offLH3, 64, 2}, {offHH3, 64, 3}, {offLL3, 64, 0},
}

var extendedBands = [...]progressiveBand{
	{0, 1023, 7}, {1023, 1023, 8}, {2046, 961, 9},
	{3007, 272, 4}, {3279, 272, 5}, {3551, 256, 6},
	{3807, 72, 1}, {3879, 72, 2}, {3951, 64, 3}, {4015, 81, 0},
}

func progressiveBands(extended bool) *[10]progressiveBand {
	if extended {
		return &extendedBands
	}
	return &symmetricBands
}

func (w *tileWorkBuf) decode(job *tileJob) (DecodedTile, bool) {
	tc := job.tc
	var reuseRaster bool
	if job.upgrade {
		if !w.refine(job) {
			return DecodedTile{}, false
		}
	} else {
		payload := job.payload
		bands := progressiveBands(job.extrapolate)
		reuseRaster = job.difference && tc.pixels != nil && tc.extrapolate == job.extrapolate
		var unchanged [3]bool
		for i := range tc.planes {
			n := job.lengths[i]
			work, plane := w.planes[i], &tc.planes[i]
			unchanged[i] = !decodeCoefficients(work, payload[:n], false) && job.difference
			payload = payload[n:]
			if unchanged[i] {
				clear(plane.sign)
				plane.precision = job.precision[i]
				continue
			}
			reuseRaster = false
			plane.setBase(work, &job.precision[i], bands, job.difference)
		}
		if !reuseRaster {
			for i, skip := range unchanged {
				if skip {
					copy(w.planes[i], tc.planes[i].coeff)
				}
			}
		}
		tc.extrapolate = job.extrapolate
	}

	// Hold one raster for both the output and the cache. Multiple writes to
	// the same tile in one message keep earlier, still borrowed rasters intact.
	previous := tc.pixels
	if previous == nil || tc.borrowed {
		tc.pixels = rasters.Get().(*tileRaster)
	}
	pixels := tc.pixels
	tc.borrowed = true

	if reuseRaster {
		if pixels != previous {
			copy(pixels[:], previous[:])
		}
	} else if tc.extrapolate {
		inverseDWTExtAndConvert(w.planes[0], w.planes[1], w.planes[2], w.dwt, pixels[:])
	} else {
		for _, plane := range w.planes {
			inverseDWT(plane, w.dwt)
		}
		ycbcrToRGBA(pixels[:], w.planes[0], w.planes[1], w.planes[2])
	}
	return DecodedTile{X: job.key[0] * tileSize, Y: job.key[1] * tileSize, Data: pixels[:], owner: tc}, true
}

func (p *componentState) setBase(work []int16, precision *[10]uint8, bands *[10]progressiveBand, difference bool) {
	p.precision = *precision
	for _, band := range bands {
		samples := work[band.offset:][:band.length]
		stored := p.coeff[band.offset:][:band.length]
		signs := p.sign[band.offset:][:band.length]
		_ = stored[len(samples)-1]
		_ = signs[len(samples)-1]
		shift := precision[band.index] - 1

		// LL3 transmits differences between consecutive coefficients.
		// The upgrade stream for LL3 always carries unsigned raw bits.
		if band.index == 0 {
			differentialDecode(samples, len(samples))
		}
		if difference {
			for i, sample := range samples {
				signs[i] = coefficientSign(sample)
				v := stored[i] + (sample << shift)
				stored[i], samples[i] = v, v
			}
		} else {
			for i, sample := range samples {
				signs[i] = coefficientSign(sample)
				v := sample << shift
				stored[i], samples[i] = v, v
			}
		}
	}
}

func coefficientSign(v int16) int8 {
	return int8((v >> 15) | int16(uint16(-v)>>15))
}

func differentialDecode(coeffs []int16, n int) {
	for i := 1; i < min(n, len(coeffs)); i++ {
		coeffs[i] += coeffs[i-1]
	}
}
