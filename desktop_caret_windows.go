package main

import (
	"time"

	"golang.org/x/sys/windows"
)

func readDesktopCaret() time.Duration {
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("GetCaretBlinkTime")
	ms, _, _ := proc.Call()
	if uint32(ms) == 0xffffffff {
		return 0
	}
	if ms >= 50 && ms <= 10000 {
		return time.Duration(ms) * time.Millisecond
	}
	return cursorBlinkInterval
}
