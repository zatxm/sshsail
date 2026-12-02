package rfx

const tileSize = 64

const (
	offHL1 = 0
	offLH1 = 1024
	offHH1 = 2048
	offHL2 = 3072
	offLH2 = 3328
	offHH2 = 3584
	offHL3 = 3840
	offLH3 = 3904
	offHH3 = 3968
	offLL3 = 4032
)

// The innermost four subbands form the LL band of the next level after
// reconstruction. Work outward until the entire tile is spatial.
func inverseDWT(coefficients, scratch []int16) []int16 {
	if len(coefficients) < tileSize*tileSize {
		return coefficients
	}
	for _, level := range [...]struct{ start, side int }{{offHL3, 8}, {offHL2, 16}, {offHL1, 32}} {
		reconstructSymmetric(coefficients[level.start:], scratch, level.side)
	}
	return coefficients
}

// Horizontal lifting makes a low and high vertical plane. Inverse vertical
// lifting visits rows contiguously so it need not gather individual columns.
func reconstructSymmetric(tile, work []int16, side int) {
	stride := 2 * side
	area := side * side
	low, high := work[:2*area], work[2*area:4*area]
	for y := range side {
		start := y * side
		liftSymmetricRow(low[y*stride:][:stride], tile[3*area+start:][:side], tile[start:][:side])
		liftSymmetricRow(high[y*stride:][:stride], tile[area+start:][:side], tile[2*area+start:][:side])
	}

	for y := range side {
		l := low[y*stride:][:stride]
		h := high[y*stride:][:stride]
		prev := high[max(y-1, 0)*stride:][:stride]
		even := tile[2*y*stride:][:stride]
		for x := range even {
			even[x] = l[x] - ((prev[x] + h[x] + 1) >> 1)
		}
	}
	for y := range side - 1 {
		above := tile[2*y*stride:][:stride]
		below := tile[2*(y+1)*stride:][:stride]
		band := high[y*stride:][:stride]
		odd := tile[(2*y+1)*stride:][:stride]
		for x := range odd {
			odd[x] = (band[x] << 1) + ((above[x] + below[x]) >> 1)
		}
	}
	edge, odd := tile[(stride-2)*stride:][:stride], tile[(stride-1)*stride:][:stride]
	detail := high[(side-1)*stride:]
	for x := range odd {
		odd[x] = edge[x] + (detail[x] << 1)
	}
}

func liftSymmetricRow(dst, low, high []int16) {
	n := len(low)
	_ = high[n-1]
	_ = dst[2*n-1]
	previous := high[0]
	current := low[0] - ((previous + previous + 1) >> 1)
	for x := 1; x < n; x++ {
		h := high[x]
		next := low[x] - ((previous + h + 1) >> 1)
		dst[2*x-2] = current
		dst[2*x-1] = (previous << 1) + ((current + next) >> 1)
		current, previous = next, h
	}
	dst[2*n-2], dst[2*n-1] = current, current+(previous<<1)
}
