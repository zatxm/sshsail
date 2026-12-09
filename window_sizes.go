package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/fego/v26/ui"
)

type windowSize struct {
	Width, Height int
}

var suggestedWindowSizes = []windowSize{
	{defaultWindowWidth, defaultWindowHeight}, {1280, 720}, {1440, 900},
	{1600, 900}, {1920, 1080}, {2560, 1440},
}

func (s windowSize) String() string {
	return fmt.Sprintf("%d × %d", s.Width, s.Height)
}

func (a *workspace) windowSizeLabel(s windowSize) string {
	if s == (windowSize{}) {
		return a.tr("跟随系统")
	}
	return s.String()
}

func (s windowSize) validAt(scale float32) bool {
	if s.Width < minWindowWidth || s.Height < minWindowHeight || s.Width > 16384 || s.Height > 16384 {
		return false
	}
	// Leave room for Fego's client-side Wayland title bar and borders.
	w := math.Ceil(float64(s.Width+10) * float64(scale))
	h := math.Ceil(float64(s.Height+44) * float64(scale))
	return w <= 16384 && h <= 16384 && w*h <= 64<<20
}

func normalizeWindowSizes(sizes []windowSize) []windowSize {
	if sizes == nil {
		return nil
	}
	unique := make([]windowSize, 0, len(sizes))
	seen := make(map[windowSize]bool, len(sizes))
	for _, size := range sizes {
		if size.validAt(1) && !seen[size] {
			unique = append(unique, size)
			seen[size] = true
		}
	}
	return unique
}

func (s Settings) windowSizes() []windowSize {
	presets := s.WindowSizes
	if presets == nil {
		presets = suggestedWindowSizes
	}
	sizes := make([]windowSize, 1, 1+len(presets))
	return append(sizes, presets...)
}

func (s *Settings) normalizeWindowPresets() {
	s.WindowSizes = normalizeWindowSizes(s.WindowSizes)
	if s.WindowPreset != (windowSize{}) && !slices.Contains(s.windowSizes(), s.WindowPreset) {
		s.WindowPreset = windowSize{}
	}
}

func (s windowSize) fitScale(width, height int, systemScale float32) float32 {
	if s.Width <= 0 || s.Height <= 0 || width <= 0 || height <= 0 {
		return systemScale
	}
	// Scale uniformly, then let the layout use any extra width or height.
	return min(float32(width)/float32(s.Width), float32(height)/float32(s.Height))
}

func (a *workspace) layoutWindowContent(width, height int, scale float32) (int, int, float32) {
	a.windowContentScale = a.cfg.WindowPreset.fitScale(width, height, scale)
	return width, height, a.windowContentScale
}

func (a *workspace) contentScale() float32 {
	if a.windowContentScale > 0 {
		return a.windowContentScale
	}
	if a.w != nil {
		if _, _, scale := a.w.Size(); scale > 0 {
			return scale
		}
	}
	return 1
}

func (a *workspace) contentWidth() int {
	if a.w == nil {
		return defaultWindowWidth
	}
	w, h, scale := a.w.Size()
	if w <= 0 || scale <= 0 {
		return defaultWindowWidth
	}
	return int(float32(w) / a.cfg.WindowPreset.fitScale(w, h, scale))
}

func (a *workspace) windowSizesRow() *ui.Element {
	label := a.tr("分辨率")
	slot := ui.Box().Width(162)
	refresh := func() {
		sizes := a.cfg.windowSizes()
		options := make([]string, 0, len(sizes))
		for _, size := range sizes {
			options = append(options, a.windowSizeLabel(size))
		}
		preset := ui.Select(options, max(0, slices.Index(sizes, a.cfg.WindowPreset))).Label(label).FillWidth()
		preset.OnSelect(func(i int) {
			next := a.cfg
			next.WindowPreset = sizes[i]
			if next.WindowPreset != a.cfg.WindowPreset && !a.savePreferences(next) {
				preset.SetSelected(max(0, slices.Index(sizes, a.cfg.WindowPreset)))
			}
		})
		slot.Children(preset)
	}
	refresh()
	edit := iconButton("settings", a.tr("管理分辨率"), func() { a.editWindowSizes(refresh) })
	return settingsRow("window", label, slot, edit)
}

func (a *workspace) editWindowSizes(updated func()) {
	sizes := a.cfg.windowSizes()
	list := ui.List(len(sizes), func(i int) string { return a.windowSizeLabel(sizes[i]) }).
		SetSelected(-1).Height(228).Grow(1).Label(a.tr("尺寸预设"))
	var remove, up, down *ui.Element
	refresh := func(i int) {
		remove.Disabled(i <= 0)
		up.Disabled(i <= 1)
		down.Disabled(i <= 0 || i >= len(sizes)-1)
	}
	save := func(edited []windowSize, i int) bool {
		next := a.cfg
		next.WindowSizes = edited[1:]
		if !slices.Contains(edited, next.WindowPreset) {
			next.WindowPreset = windowSize{}
		}
		if !a.savePreferences(next) {
			return false
		}
		sizes = edited
		list.SetCount(len(sizes)).SetSelected(i)
		refresh(i)
		updated()
		return true
	}
	add := iconButton("plus", a.tr("添加尺寸"), func() {
		a.addWindowSize(sizes, func(size windowSize) bool {
			return save(append(slices.Clone(sizes), size), len(sizes))
		})
	})
	remove = iconButton("trash", a.tr("删除尺寸"), func() {
		if i := list.Selected(); i > 0 {
			save(slices.Delete(slices.Clone(sizes), i, i+1), min(i, len(sizes)-2))
		}
	})
	move := func(delta int) {
		i := list.Selected()
		j := i + delta
		if i <= 0 || j <= 0 || j >= len(sizes) {
			return
		}
		edited := slices.Clone(sizes)
		edited[i], edited[j] = edited[j], edited[i]
		save(edited, j)
	}
	up = iconButton("up", a.tr("上移"), func() { move(-1) })
	down = iconButton("down", a.tr("下移"), func() { move(1) })
	list.OnSelect(refresh)
	refresh(-1)
	actions := ui.Column(add, remove, up, down).Gap(5)
	heading := ui.WrappedText(a.tr("配置可选的分辨率")).FillWidth()
	body := ui.Column(heading, ui.Row(list, actions).Gap(10).AlignItems(ui.Start).FillWidth()).Gap(12).FillWidth()
	a.showDialog(ui.Dialog(a.tr("分辨率"), body, ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(460), nil)
}

func (a *workspace) addWindowSize(existing []windowSize, save func(windowSize) bool) {
	width := ui.TextInput("").FloatingLabel(a.tr("宽度")).Grow(1)
	height := ui.TextInput("").FloatingLabel(a.tr("高度")).Grow(1)
	problem := ui.WrappedText("").TextColor(a.cfg.colorTheme().Danger).Hidden(true).FillWidth()
	submit := func() {
		w, errW := strconv.Atoi(strings.TrimSpace(width.Text()))
		h, errH := strconv.Atoi(strings.TrimSpace(height.Text()))
		size := windowSize{w, h}
		switch {
		case errW != nil || errH != nil || !size.validAt(1):
			problem.SetText(a.trf("请输入有效的宽度和高度，至少为%s。", (windowSize{minWindowWidth, minWindowHeight}).String())).Hidden(false)
		case slices.Contains(existing, size):
			problem.SetText(a.tr("此尺寸已存在")).Hidden(false)
		default:
			if save(size) {
				a.doc.CloseDialog()
			}
		}
	}
	height.OnSubmit(submit)
	body := ui.Column(ui.Row(width, height).Gap(10).FillWidth(), problem).Gap(8).FillWidth()
	a.showDialog(ui.Dialog(a.tr("添加尺寸"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog),
		ui.PrimaryButton(a.tr("添加"), submit)).Width(360), nil)
}
