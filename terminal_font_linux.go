package main

import (
	"os/exec"
	"strconv"
	"strings"
)

func desktopTerminalFont() (string, string, float64) {
	data, err := exec.Command("gsettings", "get", "org.gnome.desktop.interface", "monospace-font-name").Output()
	if err == nil {
		value := strings.Trim(strings.TrimSpace(string(data)), "'\"")
		if i := strings.LastIndexByte(value, ' '); i > 0 {
			if points, err := strconv.ParseFloat(value[i+1:], 64); err == nil && points > 0 && points <= 96 {
				name := strings.TrimSpace(value[:i])
				for _, style := range []string{"Bold Italic", "Bold Oblique", "SemiBold Italic", "SemiBold", "Medium Italic", "Medium", "Light Italic", "Light", "Bold", "Italic", "Oblique", "Regular"} {
					if family, ok := strings.CutSuffix(name, " "+style); ok {
						return family, style, points
					}
				}
				return name, "Regular", points
			}
		}
	}
	return "monospace", "Regular", 11
}
