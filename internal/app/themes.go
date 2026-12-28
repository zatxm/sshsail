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
		{"dream-blue", "梦幻蓝", ui.Theme{
			Background: rgb(0xf0f6ff), Surface: rgb(0xffffff), Sidebar: rgb(0xe1edff), Raised: rgb(0xd3e6ff),
			Text: rgb(0x152c52), Muted: rgb(0x465e83), Border: rgb(0xc5d8f3), InputBorder: rgb(0xaac6eb),
			Accent: rgb(0x1e5ed2), AccentText: rgb(0xffffff), Ring: rgb(0x5a97f1),
		}},
		{"mint", "薄荷绿", ui.Theme{
			Background: rgb(0xeff8f4), Surface: rgb(0xfbfffd), Sidebar: rgb(0xd9efe6), Raised: rgb(0xc9e9dc),
			Text: rgb(0x163e35), Muted: rgb(0x476c62), Border: rgb(0xbadcd0), InputBorder: rgb(0x95c8b7),
			Accent: rgb(0x08755e), AccentText: rgb(0xffffff), Ring: rgb(0x2a9f81),
		}},
		{"apricot", "暖杏", ui.Theme{
			Background: rgb(0xfff6ea), Surface: rgb(0xfffcf7), Sidebar: rgb(0xf9e6d1), Raised: rgb(0xf5d9bc),
			Text: rgb(0x4b3125), Muted: rgb(0x805e48), Border: rgb(0xead2b9), InputBorder: rgb(0xd6b391),
			Accent: rgb(0xa24916), AccentText: rgb(0xffffff), Ring: rgb(0xce7838),
		}},
		{"sakura", "樱花粉", ui.Theme{
			Background: rgb(0xfff2f6), Surface: rgb(0xfffbfd), Sidebar: rgb(0xfbe0ea), Raised: rgb(0xf7d1e1),
			Text: rgb(0x53243e), Muted: rgb(0x86536a), Border: rgb(0xedc6d6), InputBorder: rgb(0xdca3bc),
			Accent: rgb(0xab345f), AccentText: rgb(0xffffff), Ring: rgb(0xd46091),
		}},
		{"midnight", "午夜蓝", ui.Theme{
			Background: rgb(0x101b2e), Surface: rgb(0x192940), Sidebar: rgb(0x0b1424), Raised: rgb(0x243955),
			Text: rgb(0xe1efff), Muted: rgb(0xa1b9d5), Border: rgb(0x304663), InputBorder: rgb(0x466487),
			Accent: rgb(0x79caff), AccentText: rgb(0x08233a), Ring: rgb(0x54aaf7),
		}},
		{"twilight", "暮光紫", ui.Theme{
			Background: rgb(0x201a2e), Surface: rgb(0x2c243d), Sidebar: rgb(0x181322), Raised: rgb(0x403352),
			Text: rgb(0xf2eaff), Muted: rgb(0xc3b2d7), Border: rgb(0x4a3d60), InputBorder: rgb(0x68537e),
			Accent: rgb(0xcfadff), AccentText: rgb(0x2a153d), Ring: rgb(0xb08fe8),
		}},
		{"pine", "松林绿", ui.Theme{
			Background: rgb(0x0e221e), Surface: rgb(0x17302b), Sidebar: rgb(0x0a1917), Raised: rgb(0x24453d),
			Text: rgb(0xe0f7ed), Muted: rgb(0xa4c9bc), Border: rgb(0x31554b), InputBorder: rgb(0x47796a),
			Accent: rgb(0x79dab1), AccentText: rgb(0x09281e), Ring: rgb(0x56b895),
		}},
		{"black-gold", "黑金", ui.Theme{
			Background: rgb(0x1b1916), Surface: rgb(0x28251f), Sidebar: rgb(0x13120f), Raised: rgb(0x403729),
			Text: rgb(0xf9efda), Muted: rgb(0xcab995), Border: rgb(0x53462e), InputBorder: rgb(0x796039),
			Accent: rgb(0xeec478), AccentText: rgb(0x302008), Ring: rgb(0xd8a34d),
		}},
		{"glacier", "冰川青", ui.Theme{
			Background: rgb(0xeaf9fc), Surface: rgb(0xf9feff), Sidebar: rgb(0xd2f0f6), Raised: rgb(0xbce5ef),
			Text: rgb(0x103e4a), Muted: rgb(0x376573), Border: rgb(0xb0dbe5), InputBorder: rgb(0x81bdcf),
			Accent: rgb(0x006e86), AccentText: rgb(0xffffff), Ring: rgb(0x1495af),
		}},
		{"deep-sea", "深海青", ui.Theme{
			Background: rgb(0x07252e), Surface: rgb(0x103640), Sidebar: rgb(0x051c24), Raised: rgb(0x154956),
			Text: rgb(0xd6f9ff), Muted: rgb(0x96c9d3), Border: rgb(0x245766), InputBorder: rgb(0x397989),
			Accent: rgb(0x53dce9), AccentText: rgb(0x032930), Ring: rgb(0x27bbcd),
		}},
		{"lavender", "薰衣草", ui.Theme{
			Background: rgb(0xf4f1ff), Surface: rgb(0xfdfbff), Sidebar: rgb(0xe8e1fc), Raised: rgb(0xdad0f9),
			Text: rgb(0x352760), Muted: rgb(0x625189), Border: rgb(0xd4c8f0), InputBorder: rgb(0xb9a5e0),
			Accent: rgb(0x6743b9), AccentText: rgb(0xffffff), Ring: rgb(0x9771e3),
		}},
		{"indigo", "星夜靛", ui.Theme{
			Background: rgb(0x161934), Surface: rgb(0x21274b), Sidebar: rgb(0x0e112a), Raised: rgb(0x323a68),
			Text: rgb(0xe6eaff), Muted: rgb(0xadb7eb), Border: rgb(0x3c467a), InputBorder: rgb(0x5966a4),
			Accent: rgb(0xa6adff), AccentText: rgb(0x151a45), Ring: rgb(0x8894ff),
		}},
		{"lime", "青柠", ui.Theme{
			Background: rgb(0xf5fae7), Surface: rgb(0xfdfff8), Sidebar: rgb(0xe5f1c6), Raised: rgb(0xd5e9a7),
			Text: rgb(0x32451a), Muted: rgb(0x536831), Border: rgb(0xcaddab), InputBorder: rgb(0xa2bf70),
			Accent: rgb(0x4d710c), AccentText: rgb(0xffffff), Ring: rgb(0x7ea82e),
		}},
		{"olive", "橄榄绿", ui.Theme{
			Background: rgb(0x202418), Surface: rgb(0x2c3220), Sidebar: rgb(0x161b10), Raised: rgb(0x404b2b),
			Text: rgb(0xf0f5d9), Muted: rgb(0xbdcb9b), Border: rgb(0x4a5832), InputBorder: rgb(0x6a7947),
			Accent: rgb(0xc6df7a), AccentText: rgb(0x213007), Ring: rgb(0x9dbc56),
		}},
		{"coral", "珊瑚红", ui.Theme{
			Background: rgb(0xfff1ee), Surface: rgb(0xfffbfa), Sidebar: rgb(0xffdfd8), Raised: rgb(0xffcac1),
			Text: rgb(0x5c2823), Muted: rgb(0x854b45), Border: rgb(0xefc2bb), InputBorder: rgb(0xdb9c94),
			Accent: rgb(0xb23b31), AccentText: rgb(0xffffff), Ring: rgb(0xe26a59),
		}},
		{"burgundy", "酒红", ui.Theme{
			Background: rgb(0x2b141d), Surface: rgb(0x401e2b), Sidebar: rgb(0x200e17), Raised: rgb(0x592c3c),
			Text: rgb(0xffe8ed), Muted: rgb(0xe2adbd), Border: rgb(0x663548), InputBorder: rgb(0x905165),
			Accent: rgb(0xff98ab), AccentText: rgb(0x410e20), Ring: rgb(0xf27495),
		}},
		{"silver", "银灰", ui.Theme{
			Background: rgb(0xf1f4f6), Surface: rgb(0xfdfefe), Sidebar: rgb(0xe2e7eb), Raised: rgb(0xd4dde3),
			Text: rgb(0x26343d), Muted: rgb(0x50606d), Border: rgb(0xc9d2d9), InputBorder: rgb(0xaab8c3),
			Accent: rgb(0x435f72), AccentText: rgb(0xffffff), Ring: rgb(0x688699),
		}},
		{"graphite", "石墨灰", ui.Theme{
			Background: rgb(0x202428), Surface: rgb(0x2a3035), Sidebar: rgb(0x171a1e), Raised: rgb(0x3a444c),
			Text: rgb(0xe9eff3), Muted: rgb(0xb2bec7), Border: rgb(0x444f59), InputBorder: rgb(0x647482),
			Accent: rgb(0xc0d4e1), AccentText: rgb(0x1b2832), Ring: rgb(0x92acbf),
		}},
	}
	for i := range themes {
		t := &themes[i].colors
		base := light
		if darkColor(t.Background) {
			base = dark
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
