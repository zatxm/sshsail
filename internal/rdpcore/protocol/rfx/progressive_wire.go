package rfx

import (
	"encoding/binary"
	"errors"
	"runtime"
	"sync"
)

// These identifiers belong to the MS-RDPEGFX progressive stream, not the
// classic CAVIDEO block layout.
const (
	blockSync       = 0xccc0
	blockCtx        = 0xccc3
	blockRegion     = 0xccc4
	blockTileSimple = 0xccc5
	blockTileFirst  = 0xccc6
	blockTileUpgr   = 0xccc7
)

// Decode reads the regions in an RFX progressive message. An incomplete
// trailing block does not discard fully decoded regions in the same message.
func (d *Decoder) Decode(stream []byte, contextID uint32) ([]Region, error) {
	if len(stream) < 6 {
		return nil, errors.New("rfx progressive: missing block header")
	}
	var regions []Region
	for len(stream) != 0 {
		kind, body, left, err := rfxBlock(stream)
		if err != nil {
			if len(regions) == 0 {
				return nil, err
			}
			d.log.Warn("incomplete progressive message", "error", err)
			break
		}
		stream = left
		switch kind {
		case blockSync:
			if len(body) < 6 || binary.LittleEndian.Uint32(body) != 0xcaccacca {
				for _, region := range regions {
					for _, tile := range region.Tiles {
						tile.Release()
					}
				}
				return nil, errors.New("rfx progressive: invalid sync block")
			}
		case blockCtx:
			if len(body) >= 4 && binary.LittleEndian.Uint16(body[1:]) == tileSize {
				d.progressiveContext(contextID)
			}
		case blockRegion:
			region, err := d.readProgressiveRegion(body, contextID)
			if err != nil {
				d.log.Warn("invalid progressive region", "error", err)
				continue
			}
			regions = append(regions, region)
		}
	}
	return regions, nil
}

func (d *Decoder) progressiveContext(id uint32) *contextState {
	if ctx := d.contexts[id]; ctx != nil {
		return ctx
	}
	ctx := &contextState{tiles: make(map[[2]int]*tileCoeffs)}
	d.contexts[id] = ctx
	return ctx
}

func (d *Decoder) readProgressiveRegion(body []byte, contextID uint32) (Region, error) {
	if len(body) < 12 || body[0] != tileSize {
		return Region{}, errors.New("invalid region header")
	}
	rectCount := int(binary.LittleEndian.Uint16(body[1:]))
	baseTables, qualityTables := int(body[3]), int(body[4])
	extrapolate := body[5]&1 != 0
	tileCount := int(binary.LittleEndian.Uint16(body[6:]))
	tileBytes := binary.LittleEndian.Uint32(body[8:])
	payload := body[12:]
	rectBytes := rectCount * 8
	baseEnd := rectBytes + baseTables*5
	prefixEnd := baseEnd + qualityTables*16
	if len(payload) < prefixEnd {
		return Region{}, errors.New("truncated rectangle or quantization table")
	}

	var region Region
	region.Rects = make([][4]uint16, rectCount)
	for i := range region.Rects {
		rect := payload[i*8:][:8]
		x, y := binary.LittleEndian.Uint16(rect), binary.LittleEndian.Uint16(rect[2:])
		right := min(65535, int(x)+int(binary.LittleEndian.Uint16(rect[4:])))
		bottom := min(65535, int(y)+int(binary.LittleEndian.Uint16(rect[6:])))
		region.Rects[i] = [4]uint16{x, y, uint16(right), uint16(bottom)}
	}

	tables := make([][10]uint8, baseTables)
	for i := range tables {
		tables[i] = unpackNibbles(payload[rectBytes+i*5:][:5])
	}
	qualities := make([][3][10]uint8, qualityTables)
	for i := range qualities {
		entry := payload[baseEnd+i*16:][:16]
		for component := range qualities[i] {
			qualities[i][component] = unpackNibbles(entry[1+component*5:][:5])
		}
	}

	tileData := payload[prefixEnd:]
	// Some servers include block overhead in tileDataSize. Each tile still
	// has to fit inside the enclosing packet and its own declared span.
	if tileBytes != 0 && uint64(tileBytes) < uint64(len(tileData)) {
		tileData = tileData[:tileBytes]
	}
	jobs := make([]tileJob, 0, min(tileCount, len(tileData)/6))
	ctx := d.progressiveContext(contextID)
	for range tileCount {
		kind, tile, left, err := rfxBlock(tileData)
		if err != nil {
			break
		}
		tileData = left
		job, ok := parseProgressiveTile(kind, tile, tables, qualities)
		if !ok {
			continue
		}
		job.tc = ctx.tiles[job.key]
		job.extrapolate = extrapolate
		if job.tc == nil && !job.upgrade {
			job.tc = ctx.createTile(job.key)
		}
		if job.tc != nil {
			jobs = append(jobs, job)
		}
	}
	region.Tiles = d.renderJobs(jobs)
	return region, nil
}

// The tile's three base quantizer indexes are followed by coordinates.
// FIRST adds a quality index to the SIMPLE header. UPGRADE uses six
// SRL/raw lengths in place of the three RLGR lengths and unused tail.
func parseProgressiveTile(kind uint16, data []byte, base [][10]uint8, progressive [][3][10]uint8) (tileJob, bool) {
	var header, firstLength, streams int
	switch kind {
	case blockTileSimple:
		header, firstLength, streams = 16, 8, 3
	case blockTileFirst:
		header, firstLength, streams = 17, 9, 3
	case blockTileUpgr:
		header, firstLength, streams = 20, 8, 6
	default:
		return tileJob{}, false
	}
	if len(data) < header {
		return tileJob{}, false
	}
	job := tileJob{
		key:        [2]int{int(binary.LittleEndian.Uint16(data[3:])), int(binary.LittleEndian.Uint16(data[5:]))},
		payload:    data[header:],
		upgrade:    kind == blockTileUpgr,
		difference: kind != blockTileUpgr && data[7]&1 != 0,
	}
	quality := uint8(0xff)
	if kind == blockTileFirst {
		quality = data[8]
	} else if job.upgrade {
		quality = data[7]
	}
	var extra [3][10]uint8
	if quality != 0xff {
		if int(quality) >= len(progressive) {
			return tileJob{}, false
		}
		extra = progressive[quality]
	}
	for i, index := range data[:3] {
		if int(index) >= len(base) {
			return tileJob{}, false
		}
		for band, step := range base[index] {
			job.precision[i][band] = max(1, step+extra[i][band])
		}
	}
	payloadBytes := 0
	for i := range streams {
		n := binary.LittleEndian.Uint16(data[firstLength+i*2:])
		job.lengths[i] = n
		payloadBytes += int(n)
	}
	if !job.upgrade {
		payloadBytes += int(binary.LittleEndian.Uint16(data[header-2:]))
	}
	return job, payloadBytes <= len(job.payload)
}

func unpackNibbles(table []byte) (quantizers [10]uint8) {
	for i, pair := range table {
		quantizers[i*2] = pair & 15
		quantizers[i*2+1] = pair >> 4
	}
	return quantizers
}

func (d *Decoder) renderJobs(jobs []tileJob) []DecodedTile {
	if len(jobs) == 0 {
		return nil
	}
	parallel := 1
	if len(jobs) >= 4 {
		parallel = min(16, runtime.GOMAXPROCS(0), len(jobs))
	}

	// Two updates to the same tile share coefficient state and must stay
	// in wire order even when the rest of the region can run in parallel.
	if parallel > 1 {
		for _, job := range jobs {
			if job.tc.inBatch {
				parallel = 1
			}
			job.tc.inBatch = true
		}
		for _, job := range jobs {
			job.tc.inBatch = false
		}
	}
	for len(d.workers) < parallel {
		var work tileWorkBuf
		initWorkBuf(&work)
		d.workers = append(d.workers, work)
	}
	results := make([]DecodedTile, len(jobs))
	render := func(first int) {
		work := &d.workers[first]
		for i := first; i < len(jobs); i += parallel {
			if tile, ok := work.decode(&jobs[i]); ok {
				results[i] = tile
			}
		}
	}
	var workers sync.WaitGroup
	for first := 1; first < parallel; first++ {
		workers.Go(func() { render(first) })
	}
	render(0)
	workers.Wait()

	output := results[:0]
	for _, tile := range results {
		if tile.Data != nil {
			output = append(output, tile)
		}
	}
	clear(results[len(output):])
	return output
}
