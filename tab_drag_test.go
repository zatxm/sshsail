package main

import (
	"slices"
	"testing"
)

func TestMoveTabToEitherSide(t *testing.T) {
	a, b, c, d := &tab{title: "a"}, &tab{title: "b"}, &tab{title: "c"}, &tab{title: "d"}
	for _, test := range []struct {
		name           string
		source, target *tab
		after, moved   bool
		want           []*tab
	}{
		{"right-before", a, d, false, true, []*tab{b, c, a, d}},
		{"right-after", a, d, true, true, []*tab{b, c, d, a}},
		{"left-before", d, a, false, true, []*tab{d, a, b, c}},
		{"left-after", d, a, true, true, []*tab{a, d, b, c}},
		{"adjacent", b, c, false, false, []*tab{a, b, c, d}},
		{"same", c, c, true, false, []*tab{a, b, c, d}},
		{"missing", d, &tab{}, false, false, []*tab{a, b, c, d}},
	} {
		t.Run(test.name, func(t *testing.T) {
			list := []*tab{a, b, c, d}
			if moved := moveTab(list, test.source, test.target, test.after); moved != test.moved || !slices.Equal(list, test.want) {
				t.Fatalf("tab move=%v, order=%v", moved, list)
			}
		})
	}
}
