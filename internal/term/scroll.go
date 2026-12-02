package term

import "slices"

// rotate rearranges the pointers only once, even when a program scrolls a
// large region by several rows. The displaced lines supply the empty rows.
func (t *Terminal) rotate(top, bottom, count int, up, toHistory bool) {
	rows := t.scr.lines[top : bottom+1]
	count = min(count, len(rows))
	if count <= 0 {
		return
	}
	cut := count
	if !up {
		cut = len(rows) - count
	}
	switch cut {
	case 1:
		first := rows[0]
		copy(rows, rows[1:])
		rows[len(rows)-1] = first
	case len(rows) - 1:
		last := rows[len(rows)-1]
		copy(rows[1:], rows)
		rows[0] = last
	default:
		if cut > 0 && cut < len(rows) {
			slices.Reverse(rows[:cut])
			slices.Reverse(rows[cut:])
			slices.Reverse(rows)
		}
	}
	if up {
		for i := len(rows) - count; i < len(rows); i++ {
			if toHistory {
				t.pushHistory(rows[i])
			}
			rows[i] = t.recycle(rows[i])
		}
	} else {
		for i := count - 1; i >= 0; i-- {
			rows[i] = t.recycle(rows[i])
		}
	}
	t.version++
}
