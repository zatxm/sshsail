package main

import (
	"image"
	"testing"
)

func TestScaledDamage(t *testing.T) {
	size := image.Pt(800, 500)
	for _, tc := range []struct{ fit, damage, want image.Rectangle }{
		{image.Rect(10, 20, 810, 520), image.Rect(0, 0, 10, 10), image.Rect(10, 20, 21, 31)},
		{image.Rect(0, 10, 1600, 1010), image.Rect(20, 30, 21, 31), image.Rect(38, 68, 44, 74)},
		{image.Rect(0, 0, 400, 250), image.Rect(798, 498, 800, 500), image.Rect(398, 248, 400, 250)},
		{image.Rect(5, 7, 828, 444), image.Rectangle{Max: size}, image.Rect(5, 7, 828, 444)},
	} {
		if got := scaledDamage(tc.damage, size, tc.fit); got != tc.want {
			t.Errorf("damage %v in %v: got %v want %v", tc.damage, tc.fit, got, tc.want)
		}
	}
}
