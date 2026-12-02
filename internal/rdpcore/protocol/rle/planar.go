package rle

import (
	"errors"
	"runtime"
	"sync"
)

const (
	planarColorLoss = 7
	planarSubsample = 8
	planarPacked    = 16
	planarOpaque    = 32
	maxPlanarSide   = 7680
)

var errPlanarData = errors.New("rdp planar: invalid bitmap data")

// DecompressPlanar expands an MS-RDPEGDI bitmap into opaque RGBA, in wire row
// order. The destination can be reused across updates.
func DecompressPlanar(dst []byte, width, height int, source []byte) ([]byte, error) {
	if len(source) == 0 || width < 1 || height < 1 || width > maxPlanarSide || height > maxPlanarSide {
		return nil, errPlanarData
	}
	flags, data := source[0], source[1:]
	count := width * height
	cw, ch := width, height
	loss := flags & planarColorLoss
	subsampled := flags&planarSubsample != 0
	if subsampled {
		if loss == 0 {
			return nil, errPlanarData
		}
		cw, ch = (width+1)/2, (height+1)/2
	}
	chromaSize := cw * ch
	alpha := flags&planarOpaque == 0
	packed := flags&planarPacked != 0
	alphaBytes := count
	minimum := count + chromaSize*2
	if packed {
		// A control octet expands to at most 47 pixels and cannot cross a row.
		alphaBytes = ((width + 46) / 47) * height
		minimum = alphaBytes + 2*((cw+46)/47)*ch
	}
	if alpha {
		minimum += alphaBytes
	}
	if len(data) < minimum {
		return nil, errPlanarData
	}
	if alpha {
		if packed {
			var err error
			data, err = decodePlanarPlane(data, nil, width, height, 0)
			if err != nil {
				return nil, err
			}
		} else {
			data = data[count:]
		}
	}
	if cap(dst) < 4*count {
		dst = make([]byte, 4*count)
	} else {
		dst = dst[:4*count]
	}

	if !packed && loss == 0 {
		mergePlanarRGB(dst, data[:count], data[count:2*count], data[2*count:3*count])
		return dst, nil
	}
	if !packed {
		luma, co, cg := data[:count], data[count:count+chromaSize], data[count+chromaSize:count+2*chromaSize]
		applyPlanarChroma(dst, luma, co, cg, 1, width, height, cw, loss, subsampled)
		return dst, nil
	}
	var err error
	data, err = decodePlanarPlane(data, dst, width, height, 4)
	if err != nil {
		return nil, err
	}
	if subsampled {
		chroma := make([]byte, 2*chromaSize)
		co, cg := chroma[:chromaSize:chromaSize], chroma[chromaSize:]
		data, err = decodePlanarPlane(data, co, cw, ch, 1)
		if err != nil {
			return nil, err
		}
		if _, err = decodePlanarPlane(data, cg, cw, ch, 1); err != nil {
			return nil, err
		}
		applyPlanarChroma(dst, dst, co, cg, 4, width, height, cw, loss, true)
		return dst, nil
	}
	data, err = decodePlanarPlane(data, dst[1:], width, height, 4)
	if err != nil {
		return nil, err
	}
	if _, err = decodePlanarPlane(data, dst[2:], width, height, 4); err != nil {
		return nil, err
	}
	for i := 0; i < len(dst); i += 4 {
		value := dst[i : i+4 : i+4]
		if loss != 0 {
			value[0], value[1], value[2] = planarColor(value[0], value[1], value[2], loss)
		}
		value[3] = 255
	}
	return dst, nil
}

// Applies the preceding row's predictor while decoding each plane into its
// channel of the destination. A nil destination validates and skips alpha.
func decodePlanarPlane(input, output []byte, width, height, step int) ([]byte, error) {
	span := width * step
	for row := 0; row < height; row++ {
		var current, previous []byte
		if output != nil {
			start := row * span
			end := start + (width-1)*step + 1
			current = output[start:end]
			if row > 0 {
				previous = output[start-span : end-span]
			}
		}
		var last byte
		for col := 0; col < width; {
			if len(input) == 0 {
				return nil, errPlanarData
			}
			command := input[0]
			input = input[1:]
			literal, repeat := int(command>>4), int(command&15)
			if repeat == 1 || repeat == 2 {
				literal, repeat = 0, 16*repeat+literal
			}
			length := literal + repeat
			if length > width-col || literal > len(input) {
				return nil, errPlanarData
			}
			samples := input[:literal]
			input = input[literal:]
			if current != nil && length != 0 {
				start, end := col*step, (col+length-1)*step
				_ = current[end]
				if previous == nil {
					for _, sample := range samples {
						last = sample
						current[start] = last
						start += step
					}
					for ; start <= end; start += step {
						current[start] = last
					}
				} else {
					_ = previous[end]
					for _, sample := range samples {
						last = (sample >> 1) ^ (0 - (sample & 1))
						current[start] = previous[start] + last
						start += step
					}
					for ; start <= end; start += step {
						current[start] = previous[start] + last
					}
				}
			}
			col += length
		}
	}
	return input, nil
}

func mergePlanarRGB(dst, r, g, b []byte) {
	paint := func(lo, hi int) {
		red, green, blue := r[lo:hi], g[lo:hi], b[lo:hi]
		out := dst[4*lo : 4*hi]
		if len(out) > 0 {
			_ = green[len(red)-1]
			_ = blue[len(red)-1]
			_ = out[len(red)*4-1]
		}
		for i := range red {
			px := out[4*i : 4*i+4 : 4*i+4]
			px[0], px[1], px[2], px[3] = red[i], green[i], blue[i], 255
		}
	}
	if len(r) < 1<<20 || runtime.GOMAXPROCS(0) < 2 {
		paint(0, len(r))
		return
	}
	parts := min(4, runtime.GOMAXPROCS(0))
	var done sync.WaitGroup
	for n := 1; n < parts; n++ {
		done.Go(func() { paint(n*len(r)/parts, (n+1)*len(r)/parts) })
	}
	paint(0, len(r)/parts)
	done.Wait()
}

func applyPlanarChroma(dst, luma, co, cg []byte, step, width, height, chromaWidth int, loss byte, subsampled bool) {
	factor := 1
	if subsampled {
		factor = 2
	}
	for y := range height {
		first := y * width
		reduced := (y / factor) * chromaWidth
		for x := range width {
			i, j := first+x, reduced+x/factor
			pixel := dst[4*i : 4*i+4 : 4*i+4]
			pixel[0], pixel[1], pixel[2] = planarColor(luma[i*step], co[j], cg[j], loss)
			pixel[3] = 255
		}
	}
}
func planarColor(luma, orange, green, loss byte) (r, g, b byte) {
	y := int(luma)
	co, cg := int(int8(orange<<(loss-1))), int(int8(green<<(loss-1)))
	redBlue := y - cg
	// Windows reverses the orange-chroma sign for its lossy RGB bitmaps.
	return clampColor(redBlue - co), clampColor(y + cg), clampColor(redBlue + co)
}
func clampColor(value int) byte { return byte(min(255, max(0, value))) }
