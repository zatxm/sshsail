package clearcodec

import "encoding/binary"

func (d *Decoder) paintBands(dst []byte, width, height int, stream []byte) error {
	stride := width * 4
	for len(stream) != 0 {
		if len(stream) < 11 {
			return errTruncated
		}
		x0 := int(binary.LittleEndian.Uint16(stream))
		x1 := int(binary.LittleEndian.Uint16(stream[2:]))
		y := int(binary.LittleEndian.Uint16(stream[4:]))
		rows := int(binary.LittleEndian.Uint16(stream[6:])) - y + 1
		background := color(stream[8:])
		stream = stream[11:]
		if x0 > x1 || x1 >= width || rows < 1 || rows > maxBandRows || y+rows > height {
			return errBounds
		}
		for x := x0; x <= x1; x++ {
			column, rest, err := d.column(stream, rows, background)
			if err != nil {
				return err
			}
			stream = rest
			offset := y*stride + x*4
			for row := 0; row < min(rows, len(column)/4); row++ {
				copy(dst[offset:offset+4], column[row*4:row*4+4])
				offset += stride
			}
		}
	}
	return nil
}

func (d *Decoder) column(stream []byte, rows int, background [4]byte) ([]byte, []byte, error) {
	if len(stream) < 2 {
		return nil, nil, errTruncated
	}
	word := binary.LittleEndian.Uint16(stream)
	stream = stream[2:]

	if word&0x8000 != 0 {
		if d.columns == nil {
			return nil, stream, nil
		}
		return d.columns[word&0x7fff], stream, nil
	}

	var short []byte
	var firstRow int
	if word&0x4000 != 0 {
		if len(stream) == 0 {
			return nil, nil, errTruncated
		}
		firstRow, stream = int(stream[0]), stream[1:]
		if d.shortColumns != nil {
			short = d.shortColumns[word&0x3fff]
		}
	} else {
		firstRow = int(word & 255)
		stop := int(word >> 8)
		n := stop - firstRow
		if n < 0 || stop > rows {
			return nil, nil, errBounds
		}
		if len(stream) < n*3 {
			return nil, nil, errTruncated
		}
		if d.shortColumns == nil {
			d.shortColumns = make([][]byte, shortColumnSlots)
		}
		short = buffer(d.shortColumns[d.shortNext], n*4)
		for i := range n {
			rgba := color(stream[i*3:])
			copy(short[i*4:], rgba[:])
		}
		d.shortColumns[d.shortNext] = short
		d.shortNext = (d.shortNext + 1) % shortColumnSlots
		stream = stream[n*3:]
	}
	if firstRow+len(short)/4 > rows {
		return nil, nil, errBounds
	}
	if d.columns == nil {
		d.columns = make([][]byte, fullColumnSlots)
	}
	out := buffer(d.columns[d.columnNext], rows*4)
	prefix := firstRow * 4
	paintRun(out[:prefix], background)
	copy(out[prefix:], short)
	paintRun(out[prefix+len(short):], background)
	d.columns[d.columnNext] = out
	d.columnNext = (d.columnNext + 1) % fullColumnSlots
	return out, stream, nil
}
