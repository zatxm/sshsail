package rfx

import "math/bits"

// refine applies a progressive pass in scratch so a truncated stream cannot
// leave any of the stored color components half upgraded.
func (w *tileWorkBuf) refine(job *tileJob) bool {
	tc := job.tc
	if w.upgradeSigns == nil {
		w.upgradeSigns = make([]int8, 3*tilePixels)
	}
	payload := job.payload
	bands := progressiveBands(tc.extrapolate)
	for i := range tc.planes {
		srlLen, rawLen := int(job.lengths[2*i]), int(job.lengths[2*i+1])
		srl := refinementRuns{bits: bitReader{data: payload[:srlLen]}, parameter: 8}
		raw := bitReader{data: payload[srlLen : srlLen+rawLen]}
		payload = payload[srlLen+rawLen:]
		state, work := &tc.planes[i], w.planes[i]
		signs := w.upgradeSigns[i*tilePixels:][:tilePixels]
		copy(work, state.coeff)
		copy(signs, state.sign)

		for _, band := range bands {
			target := job.precision[i][band.index]
			source := state.precision[band.index]
			if target >= source {
				continue
			}
			width, shift := uint32(source-target), target-1
			values := work[band.offset:][:band.length]
			polarity := signs[band.offset:][:band.length]
			if band.index == 0 {
				if raw.remaining() < len(values)*int(width) {
					return false
				}
				for index := range values {
					values[index] += int16(raw.readBits(width)) << shift
				}
				continue
			}
			for index, sign := range polarity {
				if sign != 0 {
					if raw.remaining() < int(width) {
						return false
					}
					values[index] += int16(sign) * (int16(raw.readBits(width)) << shift)
					continue
				}
				delta, ok := srl.next(width)
				if !ok {
					return false
				}
				if delta != 0 {
					polarity[index] = coefficientSign(delta)
					values[index] += delta << shift
				}
			}
		}
	}
	for i := range tc.planes {
		state := &tc.planes[i]
		copy(state.coeff, w.planes[i])
		copy(state.sign, w.upgradeSigns[i*tilePixels:][:tilePixels])
		state.precision = job.precision[i]
	}
	return true
}

type refinementRuns struct {
	bits         bitReader
	parameter    uint32
	zeros        uint32
	valuePending bool
}

// The SRL state continues across bands. Only previously zero coefficients
// consume this stream, and a new nonzero magnitude uses that band's width.
func (r *refinementRuns) next(width uint32) (int16, bool) {
	if r.zeros != 0 {
		r.zeros--
		return 0, true
	}
	if !r.valuePending {
		order := r.parameter >> riceScale
		if r.bits.remaining() == 0 {
			return 0, false
		}
		if r.bits.readBit() == 0 {
			r.zeros = (1 << order) - 1
			r.parameter = min(maxRiceParameter, r.parameter+4)
			return 0, true
		}
		if r.bits.remaining() < int(order) {
			return 0, false
		}
		r.zeros = r.bits.readBits(order)
		if r.zeros != 0 {
			r.zeros--
			r.valuePending = true
			return 0, true
		}
	}
	r.valuePending = false
	if r.bits.remaining() == 0 {
		return 0, false
	}
	negative := r.bits.readBit() != 0
	r.parameter -= min(r.parameter, 6)
	zeros, ok := r.bits.cappedZeroRun((1 << width) - 2)
	magnitude := int16(zeros + 1)
	if negative {
		magnitude = -magnitude
	}
	return magnitude, ok
}

// A unary magnitude at its maximum has no terminating one. Keep the next
// symbol's bits intact when the run reaches that implicit boundary.
func (r *bitReader) cappedZeroRun(limit uint32) (uint32, bool) {
	var count uint32
	for count < limit {
		if r.valid == 0 {
			r.fill()
			if r.valid == 0 {
				return count, false
			}
		}
		prefix := uint32(bits.LeadingZeros64(r.window))
		skip := min(prefix, r.valid, limit-count)
		count += skip
		r.valid -= skip
		r.window <<= skip
		if count < limit && skip == prefix && r.valid != 0 {
			r.window <<= 1
			r.valid--
			return count, true
		}
	}
	return count, true
}
