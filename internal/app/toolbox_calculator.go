package app

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/toolbox"
)

var calculationSymbols = strings.NewReplacer("*", " × ", "/", " ÷ ", "-", "−", "+", " + ", "#", " root ", "logtwo(", "log2(")

// Keep unmatched parentheses visible while editing.
var calculatorRoots = regexp.MustCompile(`(?:[0-9.]+|π|e|[a-z]*\([^()]+\)) root (?:−?[0-9.]+|π|e|$)|(?:sqrt|cbrt)\([0-9.eπ +−×÷!%^]*(?:\)|$)`)

type calculatorRun struct{ text, degree string }

func calculatorRuns(s string) []calculatorRun {
	var runs []calculatorRun
	for strings.Contains(s, " root ") || strings.Contains(s, "rt(") {
		m := calculatorRoots.FindStringIndex(s)
		if m == nil {
			break
		}
		if m[0] > 0 {
			runs = append(runs, calculatorRun{text: s[:m[0]]})
		}
		term := s[m[0]:m[1]]
		base, degree, indexed := strings.Cut(term, " root ")
		if !indexed {
			degree = "2"
			if strings.HasPrefix(term, "cbrt") {
				degree = "3"
			}
			base = term[4:]
			if strings.HasSuffix(base, ")") {
				base = base[1 : len(base)-1]
			}
		} else if degree == "" {
			degree = "y"
		}
		runs = append(runs, calculatorRun{text: base, degree: degree})
		s = s[m[1]:]
	}
	if s != "" {
		runs = append(runs, calculatorRun{text: s})
	}
	return runs
}

func drawCalculation(p *ui.Painter, runs []calculatorRun, y, size float32, ink ui.Color) {
	layout := func(draw bool) float32 {
		end := p.Bounds().W - 6
		x := end
		for i := len(runs) - 1; i >= 0; i-- {
			r := runs[i]
			w, h := p.Measure(r.text, size, false)
			x -= w
			if draw {
				p.Label(r.text, x, y-h/2, size, ink, false)
			}
			if r.degree != "" {
				if draw {
					drawRadical(p, r.degree, x, y, size, w, ink)
				}
				d, _ := p.Measure(r.degree, size*.58, false)
				x -= max(size*.9, d+size*.52)
			}
		}
		return end - x
	}
	if width, w := p.Bounds().W-12, layout(false); w > width {
		size = max(14, size*width/w)
	}
	layout(true)
}

func (a *workspace) toolboxCalculatorPanel(tab *toolboxTab) *ui.Element {
	var calc toolbox.Calculator
	var scientific, second, tabbing bool
	var formula, value []calculatorRun
	display := ui.Canvas(1, 82, func(p *ui.Painter) {
		t := p.Theme()
		drawCalculation(p, formula, 13, 16, t.Muted)
		if calc.Err != nil {
			drawCalculation(p, value, 53, 21, t.Danger)
		} else {
			drawCalculation(p, value, 53, 44, t.Text)
		}
	}).FillWidth().Clip()
	copyResult := func() {
		if calc.Err == nil && calc.Input != "" {
			a.w.SetClipboard(calc.Input)
			a.noticeSuccess(a.tr("已复制"))
		}
	}
	copyButton := iconButton("copy", a.tr("复制结果"), copyResult)
	var clearKey *ui.Element
	refresh := func() {
		expression := calculationSymbols.Replace(calc.Previous)
		if expression != "" {
			expression += " ="
		}
		result := calculationSymbols.Replace(calc.Input)
		if calc.Err != nil {
			expression, result = result, a.tr(calc.Err.Error())
		} else if result == "" {
			result = "0"
		} else if calc.Previous != "" && len(result) > 16 {
			if n, err := strconv.ParseFloat(calc.Input, 64); err == nil {
				result = strconv.FormatFloat(n, 'g', 14, 64)
			}
		}
		formula, value = calculatorRuns(expression), calculatorRuns(result)
		display.Label(result).Refresh()
		clearKey.SetText(calc.ClearKey())
		copyButton.Disabled(calc.Input == "" || calc.Err != nil)
	}
	press := func(key string) { calc.Press(key); refresh() }
	tab.calculatorKey = func(e fego.Event) bool {
		if e.Key == "Tab" {
			tabbing = true
			return false
		}
		if e.Control || e.Super || e.Alt {
			if (e.Control || e.Super) && !e.Alt && strings.EqualFold(e.Key, "c") {
				copyResult()
				return true
			}
			return false
		}
		key := e.Key
		if e.Shift {
			if alt := map[string]string{"=": "+", "8": "*", "9": "(", "0": ")", "5": "%", "6": "^", "1": "!"}[key]; alt != "" {
				key = alt
			}
		}
		switch key {
		case "Enter":
			if tabbing {
				return false
			}
			key = "="
		case "Escape", "Delete":
			key = "AC"
		case ",":
			key = "."
		case "Backspace":
		default:
			if len(key) != 1 || !strings.Contains("0123456789.+-*/^%!=()", key) {
				return false
			}
		}
		tabbing = false
		press(key)
		return true
	}

	panel := ui.Box().FillWidth().AlignItems(ui.Center)
	keys := ui.Box().FillWidth()
	var rebuild func()
	var surface ui.Color
	modeKey := func(name string, science bool) *ui.Element {
		text := a.tr(name)
		button := ui.Button("", func() {
			if scientific != science {
				scientific = science
				rebuild()
			}
		}).Label(text).Fill()
		label := ui.Canvas(1, 1, func(p *ui.Painter) {
			r, t := p.Bounds(), p.Theme()
			p.Rect(r, surface)
			active := scientific == science
			ink := t.Muted
			if active {
				ink = t.Accent
			}
			if tabbing && button.ContainsFocus() {
				p.RoundRect(r, 6, t.Surface)
			}
			w, h := p.Measure(text, 15, active)
			p.Label(text, (r.W-w)/2, (r.H-h)/2, 15, ink, active)
			if active {
				p.RoundRect(ui.Rect{X: (r.W - 24) / 2, Y: r.H - 2, W: 24, H: 2}, 1, ink)
			}
		}).Fill()
		width := float32(56)
		if a.cfg.language() == "en" {
			width = 88
		}
		return ui.Stack(button, label).Size(width, 34)
	}
	mode := ui.Row(modeKey("基础", false), modeKey("科学", true)).Gap(4)
	header := ui.Row(mode, ui.Box().Grow(1), copyButton).FillWidth()
	card := ui.Card(header, display, keys).Padding(18).Gap(10).Radius(20)
	panel.Children(card)
	var wide bool
	var theme ui.Theme
	rebuild = func() {
		theme = a.cfg.colorTheme()
		wide = panel.Bounds().W >= 650
		paper, ink := theme.Surface, theme.Text
		tint := func(percent int) ui.Color {
			channel := func(x, y uint8) uint8 { return uint8((int(x)*(100-percent) + int(y)*percent) / 100) }
			return ui.RGB(channel(paper.R, ink.R), channel(paper.G, ink.G), channel(paper.B, ink.B))
		}
		surface = tint(6)
		card.Background(surface).Border(tint(9))
		mode.Refresh()
		var numbers []*ui.Element
		for i, key := range []string{
			"Backspace", "AC", "%", "÷",
			"7", "8", "9", "×",
			"4", "5", "6", "−",
			"1", "2", "3", "+",
			"±", "0", ".", "=",
		} {
			font := float32(21)
			if i%4 == 3 {
				font = 25
			}
			b := ui.Button(key, func() { press(key) })
			switch key {
			case "Backspace":
				b.SetText("").Label(a.tr("退格")).Fill().Radius(12).Background(paper).Border(paper)
				b = ui.Stack(b, sizedGlyph("backspace", 20, &ui.Theme{Muted: ink})).Center()
			case "AC":
				b.OnClick(func() { press(calc.ClearKey()) })
				clearKey = b
				font = 17
			}
			numbers = append(numbers, b.Background(paper).Border(paper).TextColor(ink).FontSize(font).Radius(12).Height(50))
		}
		basic := ui.Grid(4, numbers...).Gap(8).FillWidth()
		if !scientific {
			card.Width(366)
			keys.Children(basic)
		} else {
			science := calculatorScience(second, calc.Radians, paper, ink, func(key string) {
				switch key {
				case "2nd":
					second = !second
				case "Rad":
					calc.Radians = !calc.Radians
				default:
					press(key)
					return
				}
				rebuild()
			})
			if wide {
				card.Width(780)
				keys.Children(ui.Row(science.Grow(6), basic.Grow(4)).Gap(20).FillWidth())
			} else {
				card.Width(416)
				keys.Children(ui.Column(science, basic).Gap(14).FillWidth())
			}
		}
		refresh()
	}
	tab.layoutCalculator = func() {
		if scientific && wide != (panel.Bounds().W >= 650) || theme != a.cfg.colorTheme() {
			rebuild()
		}
	}
	rebuild()
	return panel
}

// A font's square root sign stops at the start of the radicand.
// Draw the hook and bar together, with the index tucked above the hook.
func drawRadical(p *ui.Painter, degree string, x, y, size, width float32, ink ui.Color) {
	w, h := p.Measure(degree, size*.58, false)
	p.Label(degree, x-size*.48-w, y-size*.32-h/2, size*.58, ink, false)
	path := iconPaths.Get().(*ui.Path)
	path.Reset()
	path.MoveTo(x-size*.83, y+size*.06)
	path.LineTo(x-size*.66, y+size*.06)
	path.LineTo(x-size*.47, y+size*.40)
	path.LineTo(x-size*.18, y-size*.44)
	path.LineTo(x+width+size*.06, y-size*.44)
	p.StrokePath(path, size*.075, ink)
	iconPaths.Put(path)
}

func calculatorScience(second, radians bool, fill, ink ui.Color, press func(string)) *ui.Element {
	labels := map[string]string{
		"^2": "x^2", "^3": "x^3", "^": "x^y", "e^": "e^x", "10^": "10^x", "2^": "2^x",
		"sqrt": "√x", "cbrt": "3√x", "#": "y√x", "!": "x!", "log": "log10", "logtwo": "log2", "m-": "m−",
	}
	if radians {
		labels["Rad"] = "Deg"
	}
	var keys []*ui.Element
	for _, key := range []string{
		"(", ")", "mc", "m+", "m-", "mr",
		"2nd", "^2", "^3", "^", "e^", "10^",
		"1/x", "sqrt", "cbrt", "#", "ln", "log",
		"!", "sin", "cos", "tan", "e", "EE",
		"Rand", "sinh", "cosh", "tanh", "π", "Rad",
	} {
		if second {
			switch key {
			case "sin", "cos", "tan", "sinh", "cosh", "tanh":
				key = "a" + key
			case "e^":
				key = "2^"
			case "log":
				key = "logtwo"
			}
		}
		label := labels[key]
		if label == "" {
			label = key
		}
		click := func() { press(key) }
		b := ui.Button(label, click).FontSize(15).Background(fill).Border(fill).TextColor(ink).Radius(12)
		if len(label) >= 5 {
			b.FontSize(13)
		}
		if key == "2nd" && second {
			b.Bold()
		}
		if degree, _, root := strings.Cut(label, "√"); root {
			if degree == "" {
				degree = "2"
			}
			formula := ui.Canvas(40, 24, func(p *ui.Painter) {
				w, h := p.Measure("x", 16, false)
				x := (p.Bounds().W - w + 14) / 2
				drawRadical(p, degree, x, 12, 16, w, ink)
				p.Label("x", x, 13-h/2, 16, ink, false)
			})
			b = ui.Stack(b.SetText("").Label(label).Fill(), formula).Center()
		}
		base, exp, _ := strings.Cut(label, "^")
		if key == "log" || key == "logtwo" {
			base, exp = "log", label[3:]
		}
		if exp != "" {
			// Use ordinary glyphs for superscripts and subscripts on every platform.
			formula := ui.Canvas(40, 24, func(p *ui.Painter) {
				w, h := p.Measure(base, 16, false)
				x, _ := p.Measure(exp, 11, false)
				left := (p.Bounds().W - w - x) / 2
				offset, y := left+w, float32(0)
				if base == "log" {
					y = 10
				}
				p.Label(base, left, (24-h)/2+1, 16, ink, false)
				p.Label(exp, offset, y, 11, ink, false)
			})
			b = ui.Stack(b.SetText("").Label(label).Fill(), formula).Center()
		}
		keys = append(keys, b.Height(50))
	}
	return ui.Grid(6, keys...).Gap(8).FillWidth()
}
