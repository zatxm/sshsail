package rfx

// Progressive reduce-extrapolate tiles keep an extra low-frequency sample
// at the right and bottom. The final level has an additional low sample to
// reconstruct an even tile size without adding a high-frequency coefficient.
func inverseDWTExtAndConvert(y, cb, cr, work []int16, pixels []byte) {
	for _, component := range [...][]int16{y, cb, cr} {
		reconstructExtrapolated(component[3807:], work, 9, 8)
		reconstructExtrapolated(component[3007:], work, 17, 16)
		reconstructExtrapolated(component, work, 33, 31)
	}
	ycbcrToRGBA(pixels, y, cb, cr)
}

func toInt16(sample int32) int16 {
	narrow := int16(sample)
	if int32(narrow) == sample {
		return narrow
	}
	if sample < 0 {
		return -32768
	}
	return 32767
}

func reconstructExtrapolated(tile, work []int16, lowSize, highSize int) {
	width := lowSize + highSize
	crossArea := lowSize * highSize
	highHigh := 2 * crossArea
	lowLow := highHigh + highSize*highSize

	// Horizontal output is ordered low vertical band, high vertical band.
	for row := range lowSize {
		i, j := row*lowSize, row*highSize
		liftExtrapolatedRow(work[row*width:][:width], tile[lowLow+i:][:lowSize], tile[j:][:highSize])
	}
	for row := range highSize {
		i, j := row*lowSize, row*highSize
		liftExtrapolatedRow(work[(lowSize+row)*width:][:width], tile[crossArea+i:][:lowSize], tile[highHigh+j:][:highSize])
	}

	// Reconstruct contiguous output scanlines with the exact rounding of the
	// reduce-extrapolate filter and saturate after each lifting step.
	liftExtrapolatedColumns(tile, work, lowSize, highSize)
}

func liftExtrapolatedRow(dst, low, high []int16) {
	n := len(high)
	_ = low[n]
	_ = dst[2*n]
	h := int32(high[0])
	even := toInt16(int32(low[0]) - h)
	for x := 1; x < n; x++ {
		nextH := int32(high[x])
		nextEven := toInt16(int32(low[x]) - (h+nextH)/2)
		dst[2*x-2] = even
		dst[2*x-1] = toInt16((int32(even)+int32(nextEven))/2 + 2*h)
		even, h = nextEven, nextH
	}

	extra := len(low) == n+2
	correction := h
	if extra {
		correction /= 2
	}
	right := toInt16(int32(low[n]) - correction)
	dst[2*n-2] = even
	dst[2*n-1] = toInt16((int32(even)+int32(right))/2 + 2*h)
	dst[2*n] = right
	if extra {
		dst[2*n+1] = toInt16((int32(right) + int32(low[n+1])) / 2)
	}
}

func liftExtrapolatedColumns(dst, work []int16, lowRows, highRows int) {
	width := lowRows + highRows
	high := work[lowRows*width:]
	first := dst[:width]
	for x := range first {
		first[x] = toInt16(int32(work[x]) - int32(high[x]))
	}
	for y := 1; y < highRows; y++ {
		prevH := high[(y-1)*width:][:width]
		nextH := high[y*width:][:width]
		low := work[y*width:][:width]
		above := dst[(2*y-2)*width:][:width]
		between := dst[(2*y-1)*width:][:width]
		below := dst[2*y*width:][:width]
		for x := range below {
			h := int32(prevH[x])
			even := toInt16(int32(low[x]) - (h+int32(nextH[x]))/2)
			below[x] = even
			between[x] = toInt16((int32(above[x])+int32(even))/2 + 2*h)
		}
	}

	lastHigh := high[(highRows-1)*width:][:width]
	lastLow := work[highRows*width:][:width]
	above := dst[(2*highRows-2)*width:][:width]
	between := dst[(2*highRows-1)*width:][:width]
	below := dst[2*highRows*width:][:width]
	extraEdge := lowRows == highRows+2
	for x := range below {
		h := int32(lastHigh[x])
		correction := h
		if extraEdge {
			correction /= 2
		}
		even := toInt16(int32(lastLow[x]) - correction)
		below[x] = even
		between[x] = toInt16((int32(above[x])+int32(even))/2 + 2*h)
	}
	if extraEdge {
		out := dst[(width-1)*width:][:width]
		samples := work[(lowRows-1)*width:][:width]
		for x := range out {
			out[x] = toInt16((int32(below[x]) + int32(samples[x])) / 2)
		}
	}
}
