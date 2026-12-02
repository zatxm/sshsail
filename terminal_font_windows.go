package main

import "golang.org/x/sys/windows/registry"

func desktopTerminalFont() (string, string, float64) {
	family, style, points := "Consolas", "Regular", 12.0
	key, err := registry.OpenKey(registry.CURRENT_USER, `Console`, registry.QUERY_VALUE)
	if err != nil {
		return family, style, points
	}
	defer key.Close()
	if name, _, err := key.GetStringValue("FaceName"); err == nil && name != "" && name != "__DefaultTTFont__" {
		family = name
	}
	if weight, _, _ := key.GetIntegerValue("FontWeight"); weight >= 700 {
		style = "Bold"
	}
	if size, _, err := key.GetIntegerValue("FontSize"); err == nil {
		if height := size >> 16; height > 0 && height <= 128 {
			points = float64(height) * 72 / 96
		}
	}
	return family, style, points
}
