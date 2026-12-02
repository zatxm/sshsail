package rfx

// The wavelet output has five fractional bits. Use a 16-bit fixed point
// inverse color matrix and apply the luminance bias before reducing to bytes.
func ycbcrToRGBA(dst []byte, y, cb, cr []int16) {
	_ = dst[tilePixels*4-1]
	_ = cb[tilePixels-1]
	_ = cr[tilePixels-1]
	for i, sample := range y[:tilePixels] {
		luminance := (int64(sample) + 128*32) << 16
		u, v := int64(cb[i]), int64(cr[i])
		r := componentByte(luminance + 91916*v)
		g := componentByte(luminance - 22527*u - 46819*v)
		b := componentByte(luminance + 115992*u)
		dst[4*i], dst[4*i+1], dst[4*i+2], dst[4*i+3] = r, g, b, 255
	}
}

func componentByte(value int64) byte {
	channel := int32(value >> 21)
	switch {
	case uint32(channel) < 256:
		return byte(channel)
	case channel < 0:
		return 0
	default:
		return 255
	}
}
