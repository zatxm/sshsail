// Package termsize describes the character grid and drawable area of a terminal.
package termsize

type Size struct {
	Cols, Rows              int
	PixelWidth, PixelHeight int
}
