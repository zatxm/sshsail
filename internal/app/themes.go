package app

import "github.com/zatxm/fego/v26/ui"

type appTheme struct {
	id, label string
	colors    ui.Theme
}

// The first entry is also the fallback for older or unknown preferences.
var appThemes = func() []appTheme {
	light, dark := ui.Light, ui.Dark
	light.Muted = ui.RGB(89, 89, 89)
	dark.Muted = ui.RGB(184, 184, 184)
	rgb := func(c uint32) ui.Color { return ui.RGB(uint8(c>>16), uint8(c>>8), uint8(c)) }
	themes := []appTheme{
		{"light", "经典白", light},
		{"dark", "经典黑", dark},
		{"warm-paper", "暖纸", ui.Theme{
			Background: rgb(0xfdf6e3), Surface: rgb(0xf3edda), Sidebar: rgb(0xeee8d5), Raised: rgb(0xdfca88),
			Text: rgb(0x405258), Muted: rgb(0x485957), Border: rgb(0xddd6c1), InputBorder: rgb(0xbcb194),
			Accent: rgb(0x806111), AccentText: rgb(0xfffbed), Ring: rgb(0x99732a),
		}},
		{"deep-sea", "深海青", ui.Theme{
			Background: rgb(0x002b36), Surface: rgb(0x073641), Sidebar: rgb(0x00212b), Raised: rgb(0x004a5b),
			Text: rgb(0xb7cac9), Muted: rgb(0x9ab9bc), Border: rgb(0x164552), InputBorder: rgb(0x35636d),
			Accent: rgb(0x52c7bc), AccentText: rgb(0x002c34), Ring: rgb(0x36a89d),
		}},
		{"quiet-light", "静谧灰", ui.Theme{
			Background: rgb(0xf5f5f5), Surface: rgb(0xfcfcfc), Sidebar: rgb(0xeeeeed), Raised: rgb(0xd9e6d0),
			Text: rgb(0x38383e), Muted: rgb(0x585960), Border: rgb(0xd9d9d7), InputBorder: rgb(0xbcbac2),
			Accent: rgb(0x705697), AccentText: rgb(0xfdfaff), Ring: rgb(0x9769dc),
		}},
		{"graphite", "石墨灰", ui.Theme{
			Background: rgb(0x1f1f1f), Surface: rgb(0x272727), Sidebar: rgb(0x181818), Raised: rgb(0x353638),
			Text: rgb(0xd1d1d1), Muted: rgb(0xafb2b6), Border: rgb(0x38393b), InputBorder: rgb(0x535457),
			Accent: rgb(0x68baff), AccentText: rgb(0x102942), Ring: rgb(0x3989cb),
		}},
		{"dream-blue", "梦幻蓝", ui.Theme{
			Background: rgb(0xf1f6fc), Surface: rgb(0xfafcff), Sidebar: rgb(0xe4edf8), Raised: rgb(0xcfe3fa),
			Text: rgb(0x263c53), Muted: rgb(0x4a5d75), Border: rgb(0xcddbeb), InputBorder: rgb(0xa6bdd8),
			Accent: rgb(0x105ea9), AccentText: rgb(0xffffff), Ring: rgb(0x4a8bcf),
		}},
		{"midnight", "午夜蓝", ui.Theme{
			Background: rgb(0x10213a), Surface: rgb(0x192e49), Sidebar: rgb(0x0b192e), Raised: rgb(0x263f62),
			Text: rgb(0xdee9fa), Muted: rgb(0xacbfd9), Border: rgb(0x304460), InputBorder: rgb(0x496489),
			Accent: rgb(0x8cc4ff), AccentText: rgb(0x0d2647), Ring: rgb(0x639be3),
		}},
		{"mint", "薄荷绿", ui.Theme{
			Background: rgb(0xf0f7f3), Surface: rgb(0xfbfffd), Sidebar: rgb(0xe2efe9), Raised: rgb(0xcce5d9),
			Text: rgb(0x254238), Muted: rgb(0x465f57), Border: rgb(0xcadfd4), InputBorder: rgb(0xa6c7b8),
			Accent: rgb(0x136f59), AccentText: rgb(0xffffff), Ring: rgb(0x33997c),
		}},
		{"pine", "松林绿", ui.Theme{
			Background: rgb(0x172822), Surface: rgb(0x1f322c), Sidebar: rgb(0x10201b), Raised: rgb(0x2e453c),
			Text: rgb(0xdcece2), Muted: rgb(0xabc4b7), Border: rgb(0x314a41), InputBorder: rgb(0x4f6a60),
			Accent: rgb(0x8ed6b6), AccentText: rgb(0x0d3325), Ring: rgb(0x5eb591),
		}},
		{"lavender", "薰衣草", ui.Theme{
			Background: rgb(0xf5f3fa), Surface: rgb(0xfcfbfe), Sidebar: rgb(0xebe7f5), Raised: rgb(0xddd6f0),
			Text: rgb(0x39354a), Muted: rgb(0x59556a), Border: rgb(0xdcd6eb), InputBorder: rgb(0xbcb1d4),
			Accent: rgb(0x6e50a3), AccentText: rgb(0xffffff), Ring: rgb(0x9375be),
		}},
		{"black-gold", "黑金", ui.Theme{
			Background: rgb(0x231e18), Surface: rgb(0x30281e), Sidebar: rgb(0x1c1813), Raised: rgb(0x443727),
			Text: rgb(0xebd6b5), Muted: rgb(0xc9b399), Border: rgb(0x493c2f), InputBorder: rgb(0x685642),
			Accent: rgb(0xe9bb78), AccentText: rgb(0x2f2111), Ring: rgb(0xc19454),
		}},
	}
	for i := range themes {
		t := &themes[i].colors
		base := light
		t.DialogBackdrop = ui.RGBA(t.Text.R, t.Text.G, t.Text.B, 76)
		if darkColor(t.Background) {
			base = dark
			t.DialogBackdrop = ui.RGBA(0, 0, 0, 96)
		}
		t.Chart, t.Danger, t.FontSize = base.Chart, base.Danger, 15
	}
	return themes
}()

func themeIndex(id string) int {
	for i := range appThemes {
		if appThemes[i].id == id {
			return i
		}
	}
	return 0
}

func (s Settings) colorTheme() ui.Theme {
	return appThemes[themeIndex(s.Theme)].colors
}

func (s Settings) statusColor(failed bool) ui.Color {
	theme := s.colorTheme()
	if failed {
		return theme.Danger
	}
	return theme.Muted
}

// SuccessColor keeps successful actions legible on light and dark backgrounds.
func SuccessColor(background ui.Color) ui.Color {
	if darkColor(background) {
		return ui.RGB(74, 222, 128)
	}
	return ui.RGB(21, 128, 61)
}

func (s Settings) resultColor(failed bool) ui.Color {
	theme := s.colorTheme()
	if failed {
		return theme.Danger
	}
	return SuccessColor(theme.Background)
}

func (s Settings) taskColor(succeeded, failed bool) ui.Color {
	if succeeded || failed {
		return s.resultColor(failed)
	}
	return s.colorTheme().Muted
}

func darkColor(c ui.Color) bool {
	return int(c.R)*299+int(c.G)*587+int(c.B)*114 < 140000
}
