//go:build !windows

package main

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Query the desktop outside the UI thread.
func readDesktopCaret() time.Duration {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	read := func(program string, args ...string) string {
		data, _ := exec.CommandContext(ctx, program, args...).Output()
		return strings.TrimSpace(string(data))
	}
	if runtime.GOOS == "linux" {
		if read("gsettings", "get", "org.gnome.desktop.interface", "cursor-blink") == "false" {
			return 0
		}
		n, _ := strconv.Atoi(read("gsettings", "get", "org.gnome.desktop.interface", "cursor-blink-time"))
		if n >= 100 && n <= 10000 {
			return time.Duration(n) * time.Millisecond / 2
		}
	}
	if runtime.GOOS == "darwin" {
		on, e := strconv.Atoi(read("defaults", "read", "-g", "NSTextInsertionPointBlinkPeriodOn"))
		if e == nil && (on > 10000 || read("defaults", "read", "-g", "NSTextInsertionPointBlinkPeriodOff") == "0") {
			return 0
		}
		if on >= 50 && on <= 10000 {
			return time.Duration(on) * time.Millisecond
		}
	}
	return cursorBlinkInterval
}
