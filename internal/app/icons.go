package app

import (
	"math"
	"sync"

	"github.com/zatxm/fego/v26/ui"
)

var iconPaths = sync.Pool{New: func() any { return new(ui.Path) }}

func glyph(name string) *ui.Element {
	return sizedGlyph(name, 20)
}

func sizedGlyph(name string, size float32, palette ...*ui.Theme) *ui.Element {
	scale := size / 20
	return ui.Canvas(size, size, func(p *ui.Painter) {
		theme := p.Theme()
		if len(palette) > 0 {
			theme = *palette[0]
		}
		tone := func(c ui.Color) ui.Color {
			if p.Disabled() {
				c.A = 80
			}
			return c
		}
		ink := tone(theme.Muted)
		// Strokes share one path so joins and arcs are rasterized as a whole.
		stroke := iconPaths.Get().(*ui.Path)
		stroke.Reset()
		strokeWidth := float32(1.6)
		defer func() {
			p.StrokePath(stroke, strokeWidth*scale, ink)
			iconPaths.Put(stroke)
		}()
		line := func(x, y, X, Y float32) {
			stroke.MoveTo(x*scale, y*scale)
			stroke.LineTo(X*scale, Y*scale)
		}
		to := func(x, y float32) { stroke.LineTo(x*scale, y*scale) }
		circle := func(x, y, r float32, c ui.Color) { p.Circle(x*scale, y*scale, r*scale, c) }
		roundRect := func(x, y, w, h, r float32, c ui.Color) {
			p.RoundRect(ui.Rect{X: x * scale, Y: y * scale, W: w * scale, H: h * scale}, r*scale, c)
		}
		path := func(pts ...float32) {
			n := len(pts)
			closed := n >= 6 && pts[0] == pts[n-2] && pts[1] == pts[n-1]
			if closed {
				n -= 2
			}
			stroke.MoveTo(pts[0]*scale, pts[1]*scale)
			for i := 2; i+1 < n; i += 2 {
				stroke.LineTo(pts[i]*scale, pts[i+1]*scale)
			}
			if closed {
				stroke.Close()
			}
		}
		// arcTo continues the current contour with a line to the arc start;
		// arc starts a new one. Angles are degrees clockwise from +X, as on screen.
		arcPath := func(cx, cy, r, from, until float32, join bool) {
			a := float64(from) * math.Pi / 180
			end := float64(until) * math.Pi / 180
			at := func(t float64) (float32, float32) {
				return (cx + r*float32(math.Cos(t))) * scale, (cy + r*float32(math.Sin(t))) * scale
			}
			x, y := at(a)
			if join {
				stroke.LineTo(x, y)
			} else {
				stroke.MoveTo(x, y)
			}
			steps := int(math.Ceil(math.Abs(end-a) / (math.Pi / 2)))
			step := (end - a) / float64(max(steps, 1))
			k := float32(4.0/3*math.Tan(step/4)) * r * scale
			for range steps {
				b := a + step
				x0, y0 := at(a)
				x1, y1 := at(b)
				sa, ca := math.Sincos(a)
				sb, cb := math.Sincos(b)
				stroke.CubicTo(x0-k*float32(sa), y0+k*float32(ca), x1+k*float32(sb), y1-k*float32(cb), x1, y1)
				a = b
			}
		}
		arc := func(cx, cy, r, from, to float32) { arcPath(cx, cy, r, from, to, false) }
		arcTo := func(cx, cy, r, from, to float32) { arcPath(cx, cy, r, from, to, true) }
		ring := func(cx, cy, r float32) {
			arc(cx, cy, r, 0, 360)
			stroke.Close()
		}
		outline := func(x, y, w, h, r float32) {
			arc(x+r, y+r, r, 180, 270)
			arcTo(x+w-r, y+r, r, 270, 360)
			arcTo(x+w-r, y+h-r, r, 0, 90)
			arcTo(x+r, y+h-r, r, 90, 180)
			stroke.Close()
		}
		switch name {
		case "toolbox":
			arc(13.2, 6.8, 5, 158, 278)
			to(10.5, 5.2)
			to(11.4, 8.6)
			to(14.8, 9.5)
			arcTo(13.2, 6.8, 5, -8, 112)
			arcTo(4, 16, 2, 45, 225)
			stroke.Close()
		case "format-heading":
			line(3, 5, 3, 15)
			line(10, 5, 10, 15)
			line(3, 10, 10, 10)
			path(13, 9, 15.5, 7, 15.5, 15)
		case "format-bold":
			path(5, 4, 11, 4, 13.5, 5, 14, 7.5, 12, 10, 5, 10, 5, 4)
			path(5, 10, 12, 10, 14.5, 11.5, 14.5, 14, 12, 16, 5, 16, 5, 10)
		case "format-italic":
			line(9, 4, 16, 4)
			line(4, 16, 11, 16)
			line(12.5, 4, 7.5, 16)
		case "format-code":
			path(6, 6, 2.5, 10, 6, 14)
			path(14, 6, 17.5, 10, 14, 14)
			line(11.5, 5, 8.5, 15)
		case "format-fence":
			path(7, 3, 5, 3, 5, 8, 3, 10, 5, 12, 5, 17, 7, 17)
			path(13, 3, 15, 3, 15, 8, 17, 10, 15, 12, 15, 17, 13, 17)
		case "format-bullets", "format-numbers":
			for i := range 3 {
				y := float32(5 + 5*i)
				line(8, y, 17, y)
				if name == "format-bullets" {
					circle(4, y, 1.35, ink)
				} else {
					p.Label([]string{"1", "2", "3"}[i], 2*scale, (y-5)*scale, 7*scale, ink, true)
				}
			}
		case "format-quote":
			for _, x := range []float32{4, 11} {
				path(x, 6, x+4, 6, x+4, 10, x, 10, x, 6)
				path(x+4, 10, x+3, 13, x+1, 15)
			}
		case "format-table":
			path(3, 4, 17, 4, 17, 16, 3, 16, 3, 4)
			line(3, 8, 17, 8)
			line(3, 12, 17, 12)
			line(10, 4, 10, 16)
		case "format-rule":
			line(3, 10, 17, 10)
		case "cloud-sync", "cloud-download", "cloud-upload":
			path(5, 13, 3.5, 12.6, 2.2, 11.4, 1.8, 9.5, 2.4, 7.6, 4, 6.4, 5.8, 6.1,
				6.8, 4.1, 8.5, 2.8, 10.8, 2.5, 13, 3.2, 14.8, 5.1, 15.2, 6.8,
				17, 7.2, 18.3, 8.5, 18.6, 10.1, 18.1, 11.7, 16.8, 12.9)
			switch name {
			case "cloud-sync":
				path(6.5, 11, 13, 11, 10.8, 8.8)
				path(13.5, 15.5, 7, 15.5, 9.2, 17.7)
			case "cloud-upload":
				line(10, 8.5, 10, 17)
				path(6.6, 11.9, 10, 8.5, 13.4, 11.9)
			default:
				line(10, 8.5, 10, 17)
				path(6.6, 13.6, 10, 17, 13.4, 13.6)
			}
		case "sync":
			path(3, 7, 15.5, 7, 12, 3.5)
			path(17, 13, 4.5, 13, 8, 16.5)
		case "import":
			path(3, 11, 3, 17, 17, 17, 17, 11)
			line(10, 2.5, 10, 12)
			path(6.5, 8.5, 10, 12, 13.5, 8.5)
		case "backspace":
			path(1, 10, 6, 4, 18, 4, 18, 16, 6, 16, 1, 10)
			line(9, 7.5, 14, 12.5)
			line(14, 7.5, 9, 12.5)
		case "history":
			path(2.5, 3.5, 2.5, 8.5, 7.3, 8.5)
			arc(10.2, 10.1, 7.5, 195, 495)
			path(10.2, 6.2, 10.2, 10.1, 13.3, 12)
		case "connection-test":
			path(1.5, 10, 5.5, 10, 8, 4, 11.5, 16, 14, 10, 18.5, 10)
		case "mcp":
			// A connector with two pins and a cable at the opposite end.
			path(4.5, 9.5, 10, 4, 16.5, 10.5, 11, 16, 9, 16.5, 7.2, 15.8, 4.8, 13.4, 4, 11.6, 4.5, 9.5)
			line(12, 6, 15.8, 2.2)
			line(14.5, 8.5, 18.3, 4.7)
			path(6.1, 14.7, 3.5, 17.3, 1.5, 17.3)
		case "keychain":
			arc(13.1, 6.9, 4.9, 155, 475)
			to(9, 13)
			to(7, 13)
			to(7, 15.2)
			to(5, 15.2)
			to(5, 17.8)
			to(2, 17.8)
			to(2, 15.6)
			stroke.Close()
			circle(14.2, 5.8, 1.1, ink)
		case "ai":
			strokeWidth = 1.45
			path(5, 15.5, 5, 18.5, 9.4, 15.5)
			arcTo(15.5, 12.5, 3, 90, 0)
			arcTo(15.5, 5, 3, 0, -90)
			arcTo(4.5, 5, 3, -90, -180)
			arcTo(4.5, 12.5, 3, 180, 90)
			stroke.Close()
			path(5.2, 12, 7.9, 5.6, 10.6, 12)
			line(6.1, 10.1, 9.7, 10.1)
			line(14, 5.6, 14, 12)
		case "context-lines":
			path(2, 3, 18, 3, 18, 17, 2, 17, 2, 3)
			path(5, 6.5, 7.5, 9, 5, 11.5)
			line(10, 9, 15, 9)
			line(5, 14, 13, 14)
		case "paperclip":
			path(6.5, 10.5, 12.8, 4.2, 14.6, 3.4, 16.4, 4, 17.4, 5.6, 17.3, 7.3,
				8.4, 16.3, 6.5, 17.1, 4.7, 16.9, 3.2, 15.5, 2.7, 13.7, 3.3, 11.8,
				11, 4.1)
			path(13.9, 7.4, 7.2, 14.1, 6.1, 13.9, 5.8, 12.8, 10.6, 8)
		case "eye-off":
			path(3, 3, 17, 17)
			path(7.6, 4.8, 10, 4.3, 13.7, 5.3, 16.5, 7.5, 18.5, 10, 16.4, 12.6)
			path(13.3, 15, 10, 15.7, 6.3, 14.7, 3.5, 12.5, 1.5, 10, 4.6, 6.6)
			path(7.4, 9.4, 7.6, 11.2, 8.8, 12.4, 10.6, 12.6)
		case "chat":
			path(3, 3, 16, 3, 18, 5, 18, 13, 16, 15, 9, 15, 4, 18, 4, 15, 2, 13, 2, 5, 3, 3)
			line(6, 7, 14, 7)
			line(6, 11, 11, 11)
		case "shield-check":
			path(10, 2, 17, 5, 16.5, 11.5, 14, 15.3, 10, 18, 6, 15.3, 3.5, 11.5, 3, 5, 10, 2)
			path(6.5, 9.5, 9, 12, 13.6, 7.4)
		case "port":
			path(2.5, 4, 17.5, 4, 17.5, 13, 14, 13, 14, 16.5, 6, 16.5, 6, 13, 2.5, 13, 2.5, 4)
			for _, x := range []float32{6, 10, 14} {
				line(x, 5, x, 8)
			}
		case "remote-job":
			path(2, 3, 17, 3, 17, 8, 2, 8, 2, 3)
			line(5, 5.5, 7, 5.5)
			path(10, 11, 2, 11, 2, 16, 9, 16)
			path(13, 10.5, 18.5, 14, 13, 17.5, 13, 10.5)
		case "laptop":
			path(3, 14, 3, 4, 17, 4, 17, 14)
			path(1, 16, 3, 14, 17, 14, 19, 16, 18, 17, 2, 17, 1, 16)
		case "local-job":
			path(2, 3, 18, 3, 18, 14, 2, 14, 2, 3)
			path(8, 5.5, 12.5, 8.5, 8, 11.5, 8, 5.5)
			line(10, 14, 10, 17)
			line(6, 17, 14, 17)
		case "check-list":
			for _, y := range []float32{6, 13} {
				path(2, y, 4, y+2, 7, y-2)
				line(10, y, 18, y)
			}
		case "notes":
			outline(4, 2, 13.5, 16, 2)
			for _, y := range []float32{5.5, 10, 14.5} {
				line(2, y, 5.5, y)
			}
			line(8.7, 6.5, 14, 6.5)
			line(8.7, 10, 12.5, 10)
		case "split":
			path(2, 3, 18, 3, 18, 17, 2, 17, 2, 3)
			line(10, 3, 10, 17)
		case "search":
			ring(8.5, 8.5, 5.5)
			line(12.6, 12.6, 17, 17)
		case "export":
			path(3, 9, 3, 17, 17, 17, 17, 9)
			line(10, 12, 10, 2)
			path(6, 6, 10, 2, 14, 6)
		case "forget-login":
			ink = tone(theme.Danger)
			path(3, 11, 11, 3, 17, 9, 9, 17, 7, 17, 3, 13, 3, 11)
			line(7, 8, 13, 14)
			line(10, 17, 18, 17)
		case "replace":
			path(3, 6, 16, 6, 13, 3)
			path(17, 14, 4, 14, 7, 17)
		case "open":
			path(10, 3, 17, 3, 17, 10)
			line(17, 3, 9, 11)
			path(7, 5, 3, 5, 3, 17, 15, 17, 15, 13)
		case "save":
			path(3, 3, 14, 3, 17, 6, 17, 17, 3, 17, 3, 3)
			path(6, 3, 6, 8, 13, 8, 13, 3)
			path(6, 17, 6, 12, 14, 12, 14, 17)
		case "command-set":
			line(5, 2, 15, 2)
			outline(2, 5, 16, 12.5, 2)
			path(5.5, 8.5, 8.5, 11.2, 5.5, 14)
			line(11, 14, 14.5, 14)
		case "record":
			circle(10, 10, 7.2, ink)
			circle(10, 10, 5.7, theme.Sidebar)
			circle(10, 10, 3.4, tone(theme.Danger))
		case "recording-dot":
			circle(10, 10, 4.5, tone(theme.Danger))
		case "stop-recording":
			roundRect(4, 4, 12, 12, 2, tone(theme.Danger))
		case "playback":
			path(2, 4, 18, 4, 18, 16, 2, 16, 2, 4)
			path(8, 7, 13, 10, 8, 13, 8, 7)
		case "terminal":
			path(3, 5, 8, 10, 3, 15)
			line(10, 15, 17, 15)
		case "sessions":
			path(2, 4, 17, 4, 17, 14, 2, 14, 2, 4)
			path(5, 17, 19, 17, 19, 7)
		case "hosts":
			outline(1.7, 2.8, 16.6, 11.4, 1.8)
			line(10, 14.2, 10, 17.4)
			line(6, 17.4, 14, 17.4)
			circle(5, 10.9, 1, ink)
		case "folder-item":
			yellow := tone(ui.RGB(245, 180, 42))
			roundRect(2, 4, 8, 5, 1.4, yellow)
			roundRect(2, 6, 16, 10, 1.7, yellow)
		case "image":
			path(2.5, 3.5, 17.5, 3.5, 17.5, 16.5, 2.5, 16.5, 2.5, 3.5)
			circle(7, 8, 1.5, ink)
			path(3, 15, 7, 11.5, 9.5, 13.5, 13.5, 9.5, 17.5, 13.5)
		case "qr-code":
			for _, corner := range [][2]float32{{3, 3}, {12, 3}, {3, 12}} {
				x, y := corner[0], corner[1]
				path(x, y, x+5, y, x+5, y+5, x, y+5, x, y)
				roundRect(x+2, y+2, 1, 1, 0, ink)
			}
			path(12, 12, 12, 17, 15, 17)
			path(15, 12, 17, 12, 17, 17)
		case "logs":
			path(4, 2, 16, 2, 16, 18, 4, 18, 4, 2)
			for _, y := range []float32{6, 10, 14} {
				line(6, y, 7, y)
				line(9, y, 14, y)
			}
		case "file-item":
			ink = tone(ui.RGB(60, 143, 210))
			path(4, 2, 12, 2, 16, 6, 16, 17, 4, 17, 4, 2)
			path(12, 2, 12, 6, 16, 6)
			line(7, 10, 13, 10)
			line(7, 13, 11, 13)
		case "upload-file", "file-add":
			path(3, 2, 10, 2, 14, 6, 14, 9)
			path(10, 2, 10, 6, 14, 6)
			path(3, 2, 3, 17, 9, 17)
			line(14, 10, 14, 18)
			if name == "file-add" {
				line(10, 14, 18, 14)
			} else {
				path(10, 14, 14, 10, 18, 14)
			}
		case "upload-folder":
			path(2, 16, 2, 5, 8, 5, 10, 7, 18, 7, 18, 10)
			line(2, 16, 8, 16)
			line(14, 11, 14, 18)
			path(10, 15, 14, 11, 18, 15)
		case "file-link":
			path(8, 12, 6, 14, 4, 14, 2, 12, 2, 10, 6, 6, 8, 6)
			path(12, 8, 14, 6, 16, 6, 18, 8, 18, 10, 14, 14, 12, 14)
			line(7, 13, 13, 7)
		case "symbols":
			p.Label("Ω", 2*scale, -1*scale, 17*scale, ink, false)
		case "emoji":
			ring(10, 10, 7.6)
			circle(7.2, 8.2, .8, ink)
			circle(12.8, 8.2, .8, ink)
			path(6.2, 11.5, 8, 13.5, 10, 14, 12, 13.5, 13.8, 11.5)
		case "page-color":
			path(4, 2.8, 12.5, 2.8, 16.5, 6.8, 16.5, 17.2, 4, 17.2, 4, 2.8)
			path(12.3, 2.8, 12.3, 6.9, 16.5, 6.9)
			line(7, 10, 13.6, 10)
			line(7, 13.5, 13.6, 13.5)
		case "ink-pen", "ink-marker":
			path(2.5, 17.5, 4.3, 12, 12.8, 3.5, 16.5, 7.2, 8, 15.7, 2.5, 17.5)
			if name == "ink-marker" {
				path(2.5, 17.5, 6, 17.5, 8, 15.7, 4.3, 12)
			} else {
				line(4.3, 12, 8, 15.7)
			}
		case "ink-eraser":
			path(3, 12, 11.6, 3.4, 17, 8.8, 9.7, 16.1, 7.2, 16.1, 3, 12)
			line(6.7, 8.3, 12, 13.7)
		case "ink-width":
			roundRect(3, 4, 14, 1, 0, ink)
			roundRect(3, 8, 14, 2, 0, ink)
			roundRect(3, 13, 14, 3, 0, ink)
		case "ink-undo":
			path(7, 4, 3, 8, 7, 12)
			path(3, 8, 12, 8, 15.7, 9.8, 16.8, 13, 15, 16, 11.5, 16.7)
		case "ink-redo":
			path(13, 4, 17, 8, 13, 12)
			path(17, 8, 8, 8, 4.3, 9.8, 3.2, 13, 5, 16, 8.5, 16.7)
		case "restart":
			line(10, 1.6, 10, 9.2)
			arc(10, 10.8, 7.3, -56, 235)
			path(1.7, 4.6, 5.8, 4.6, 5.8, 8.7)
		case "refresh":
			arc(10, 10, 7, 25, 315)
			to(17, 8)
			path(17, 3.5, 17, 8, 12.5, 8)
		case "reset":
			arc(10, 10, 7, 155, -135)
			to(3, 8)
			path(3, 3.5, 3, 8, 7.5, 8)
		case "canvas-origin":
			path(2.5, 9, 10, 2.5, 17.5, 9)
			path(4.5, 8.5, 4.5, 17, 15.5, 17, 15.5, 8.5)
			path(8.5, 17, 8.5, 12, 11.5, 12, 11.5, 17)
		case "follow-dir":
			ring(10, 10, 6)
			circle(10, 10, 2, ink)
			line(10, 1.5, 10, 4)
			line(10, 16, 10, 18.5)
			line(1.5, 10, 4, 10)
			line(16, 10, 18.5, 10)
		case "eye":
			stroke.MoveTo(1.5*scale, 10*scale)
			stroke.CubicTo(4*scale, 5.6*scale, 7*scale, 4*scale, 10*scale, 4*scale)
			stroke.CubicTo(13*scale, 4*scale, 16*scale, 5.6*scale, 18.5*scale, 10*scale)
			stroke.CubicTo(16*scale, 14.4*scale, 13*scale, 16*scale, 10*scale, 16*scale)
			stroke.CubicTo(7*scale, 16*scale, 4*scale, 14.4*scale, 1.5*scale, 10*scale)
			stroke.Close()
			circle(10, 10, 2.6, ink)
		case "more":
			for _, x := range []float32{4, 10, 16} {
				circle(x, 10, 1.5, ink)
			}
		case "star":
			path(10, 2, 12.5, 7, 18, 8, 14, 12, 15, 17, 10, 14.5, 5, 17, 6, 12, 2, 8, 7.5, 7, 10, 2)
		case "host-monitor":
			arc(10, 11, 7, 155, 385)
			line(10, 11, 13, 7)
			circle(10, 11, 1.15, ink)
		case "pause":
			line(7, 4, 7, 16)
			line(13, 4, 13, 16)
		case "play":
			path(5, 3, 16, 10, 5, 17, 5, 3)
		case "files", "open-sftp":
			if name == "open-sftp" {
				ink = tone(ui.RGB(216, 154, 28))
			}
			path(2, 6, 2, 4, 8, 4, 10, 6, 17, 6, 17, 8)
			path(2, 8, 19, 8, 16, 16, 2, 16, 2, 8)
		case "settings":
			path(8, 2, 12, 2, 12.5, 4.3, 14, 5.2, 16.3, 4.4, 18.3, 7.8, 16.5, 9.4,
				16.5, 10.6, 18.3, 12.2, 16.3, 15.6, 14, 14.8, 12.5, 15.7, 12, 18, 8, 18,
				7.5, 15.7, 6, 14.8, 3.7, 15.6, 1.7, 12.2, 3.5, 10.6, 3.5, 9.4,
				1.7, 7.8, 3.7, 4.4, 6, 5.2, 7.5, 4.3, 8, 2)
			ring(10, 10, 2.8)
		case "language":
			path(2, 3, 13, 3, 13, 12, 7, 12, 3, 15, 3, 12, 2, 12, 2, 3)
			path(14, 7, 18, 7, 18, 18, 14, 15, 8, 15)
			path(5, 10, 7.5, 5, 10, 10)
			line(6, 8.5, 9, 8.5)
		case "theme":
			strokeWidth = 1.25
			if darkColor(theme.Background) {
				stroke.MoveTo(12*scale, 3*scale)
				stroke.CubicTo(8*scale, 2*scale, 3*scale, 5*scale, 3*scale, 10*scale)
				stroke.CubicTo(3*scale, 17*scale, 12*scale, 20*scale, 17*scale, 13*scale)
				stroke.CubicTo(11*scale, 14*scale, 7*scale, 7*scale, 12*scale, 3*scale)
				stroke.Close()
			} else {
				ring(10, 10, 3.6)
				for i := range 8 {
					sin, cos := math.Sincos(float64(i) * math.Pi / 4)
					x, y := float32(cos), float32(sin)
					line(10+6*x, 10+6*y, 10+8*x, 10+8*y)
				}
			}
		case "window":
			path(2, 3, 18, 3, 18, 17, 2, 17, 2, 3)
			line(2, 7, 18, 7)
			line(5, 5, 6, 5)
		case "font":
			path(2, 6, 2, 4, 13, 4, 13, 6)
			path(7.5, 4, 7.5, 16)
			line(5, 16, 10, 16)
			path(11, 10, 18, 10)
			line(14.5, 10, 14.5, 17)
		case "text-blink":
			path(2, 16, 7, 4, 12, 16)
			line(4, 12, 10, 12)
			line(14, 5, 16, 3)
			line(15, 9, 18, 9)
			line(14, 13, 16, 15)
		case "line-spacing":
			line(5, 3, 5, 17)
			path(2, 6, 5, 3, 8, 6)
			path(2, 14, 5, 17, 8, 14)
			for _, y := range []float32{4, 10, 16} {
				line(11, y, 18, y)
			}
		case "column-spacing":
			line(3, 3, 3, 17)
			line(17, 3, 17, 17)
			path(7, 7, 4, 10, 7, 13)
			path(13, 7, 16, 10, 13, 13)
			line(4, 10, 16, 10)
		case "caret", "caret-blink":
			path(6, 3, 8, 3, 10, 5, 12, 3, 14, 3)
			line(10, 5, 10, 15)
			path(6, 17, 8, 17, 10, 15, 12, 17, 14, 17)
			if name == "caret-blink" {
				line(2, 10, 5, 10)
				line(15, 10, 18, 10)
			}
		case "credential-card":
			path(2, 4, 18, 4, 18, 16, 2, 16, 2, 4)
			circle(7, 8, 1.6, ink)
			path(4, 13, 5, 11, 9, 11, 10, 13)
			line(12, 8, 16, 8)
			line(12, 12, 15, 12)
		case "chip":
			path(5, 5, 15, 5, 15, 15, 5, 15, 5, 5)
			for _, at := range []float32{7, 10, 13} {
				line(at, 2, at, 5)
				line(at, 15, at, 18)
				line(2, at, 5, at)
				line(15, at, 18, at)
			}
		case "info":
			ring(10, 10, 8)
			circle(10, 6.5, 1, ink)
			line(10, 9, 10, 14)
		case "back":
			path(10, 4, 4, 10, 10, 16)
			line(4, 10, 17, 10)
		case "keys":
			path(1, 5, 19, 5, 19, 15, 1, 15, 1, 5)
			for _, x := range []float32{5, 8, 11, 14} {
				line(x, 8, x+.5, 8)
			}
			line(6, 12, 14, 12)
		case "login":
			path(10, 3, 17, 3, 17, 17, 10, 17)
			line(2, 10, 12, 10)
			path(8, 6, 12, 10, 8, 14)
		case "device-code":
			path(2, 3, 18, 3, 18, 14, 2, 14, 2, 3)
			path(7, 6, 5, 8.5, 7, 11)
			path(13, 6, 15, 8.5, 13, 11)
			line(10, 14, 10, 17)
			line(6, 17, 14, 17)
		case "send":
			path(2, 8, 18, 2, 12, 18, 9, 11, 2, 8)
			line(9, 11, 18, 2)
		case "stop":
			roundRect(4, 4, 12, 12, 2, ink)
		case "right":
			path(7, 5, 12, 10, 7, 15)
		case "arrow-right":
			line(3, 10, 16, 10)
			path(10, 4, 16, 10, 10, 16)
		case "folder-open":
			path(2, 16, 2, 4, 8, 4, 10, 6.5, 16, 6.5, 16, 9.5)
			path(2, 16, 5, 9.5, 19, 9.5, 16, 16, 2, 16)
		case "folder":
			path(2, 16, 2, 5, 8, 5, 10, 7, 18, 7, 18, 16, 2, 16)
		case "folder-add", "folder-move":
			path(2, 17, 2, 4, 8, 4, 10, 6, 18, 6, 18, 17, 2, 17)
			line(7, 11.5, 13, 11.5)
			if name == "folder-add" {
				line(10, 8.5, 10, 14.5)
			} else {
				path(10, 8.5, 13, 11.5, 10, 14.5)
			}
		case "copy":
			path(7, 4, 17, 4, 17, 14, 7, 14, 7, 4)
			path(13, 17, 4, 17, 4, 8)
		case "clipboard-paste":
			path(7, 4.5, 4, 4.5, 4, 17.5, 16, 17.5, 16, 4.5, 13, 4.5)
			path(7, 2.5, 13, 2.5, 13, 6, 7, 6, 7, 2.5)
			line(7, 10, 13, 10)
			line(7, 13, 13, 13)
		case "tick":
			path(4, 10, 8, 14, 16, 6)
		case "unlock":
			path(4, 9, 16, 9, 16, 17, 4, 17, 4, 9)
			path(7, 9, 7, 6)
			arcTo(10, 6, 3, 180, 360)
			line(10, 12, 10, 14.5)
		case "lock", "lock-workspace":
			if name == "lock-workspace" && !p.Disabled() {
				ink = theme.Danger
			}
			line(6.3, 8.5, 6.3, 6)
			arcTo(10, 6, 3.7, 180, 360)
			to(13.7, 8.5)
			outline(3.4, 8.5, 13.2, 9.5, 2)
			circle(10, 12.6, 1.1, ink)
			line(10, 13, 10, 14.8)
		case "collapse-all":
			path(4, 3, 14, 3, 15, 4, 15, 14, 14, 15, 4, 15, 3, 14, 3, 4, 4, 3)
			path(6, 18, 16, 18, 18, 16, 18, 6)
			line(6, 9, 12, 9)
		case "certificate":
			path(5, 16, 5, 3, 15, 3, 15, 16, 10, 13, 5, 16)
			line(8, 7, 12, 7)
		case "sidebar":
			path(2, 4, 18, 4, 18, 16, 2, 16, 2, 4)
			line(8, 4, 8, 16)
		case "plus":
			line(4, 10, 16, 10)
			line(10, 4, 10, 16)
		case "minimize":
			line(5, 13, 15, 13)
		case "maximize":
			path(5, 5, 15, 5, 15, 15, 5, 15, 5, 5)
		case "close":
			line(6, 6, 14, 14)
			line(14, 6, 6, 14)
		case "edit":
			path(4, 13, 13, 4, 16, 7, 7, 16, 3, 17, 4, 13)
			line(11, 6, 14, 9)
		case "sweep":
			path(15, 2, 10, 9, 13, 11, 18, 4)
			path(10, 8, 5, 10, 2, 15, 10, 18, 14, 12, 10, 8)
			line(6, 12, 4, 16)
			line(9, 13, 7, 17)
		case "trash":
			ink = tone(theme.Danger)
			line(3, 5, 17, 5)
			path(7, 5, 7, 3, 13, 3, 13, 5)
			path(5, 5, 6, 17, 14, 17, 15, 5)
			line(10, 8, 10, 14)
		case "down":
			path(5, 8, 10, 13, 15, 8)
		case "arrow-down":
			path(4, 10, 10, 16, 16, 10)
			line(10, 3, 10, 16)
		case "up":
			path(4, 10, 10, 4, 16, 10)
			line(10, 4, 10, 17)
		}
	})
}
func iconButton(id, label string, fn func()) *ui.Element {
	return sizedIconButton(id, label, 20, fn)
}

func sizedIconButton(id, label string, size float32, fn func(), palette ...*ui.Theme) *ui.Element {
	button := ui.Box(sizedGlyph(id, size, palette...)).Size(34, 34).Center().Radius(7).Label(label).OnClick(fn)
	if id != "trash" && id != "close" && id != "more" {
		button.Tooltip(label)
	}
	return button
}
func rule() *ui.Element { return ui.Separator().Size(1, 0).FillHeight() }

func MobileIcon(name string, size float32, color ui.Color) *ui.Element {
	t := ui.Light
	t.Muted, t.Text, t.Accent = color, color, color
	return sizedGlyph(name, size, &t)
}
