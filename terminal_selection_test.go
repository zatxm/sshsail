package main

import "testing"

func TestSelectionScrollEdges(t *testing.T) {
	// Ten 20px rows start after the 8px padding. The last row starts at 188.
	for _, tc := range []struct {
		y     float32
		lines int
	}{
		{-200, 8}, {-15, 3}, {8, 2}, {27, 1}, {28, 0}, {187, 0},
		{188, -1}, {207, -1}, {230, -3}, {500, -8},
	} {
		if got := selectionScrollLines(tc.y, 10, 20); got != tc.lines {
			t.Errorf("pointer y=%g: scroll %d, want %d", tc.y, got, tc.lines)
		}
	}
}
