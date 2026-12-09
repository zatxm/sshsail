package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"

	"go.uber.org/zap"
)

type windowState struct {
	Width, Height int
	Maximized     bool
}

const defaultWindowWidth, defaultWindowHeight = 1120, 720

func (s Settings) windowMode() string {
	switch s.StartupWindow {
	case "last", "default", "maximized":
		return s.StartupWindow
	}
	if s.Maximized != nil && !*s.Maximized {
		return "default"
	}
	return "maximized"
}

func (s Settings) initialWindow(dir string, windowed bool) windowState {
	mode := s.windowMode()
	state := windowState{Width: defaultWindowWidth, Height: defaultWindowHeight, Maximized: !windowed && mode == "maximized"}
	if mode == "last" {
		var last windowState
		data, err := os.ReadFile(filepath.Join(dir, "window.json"))
		if err == nil && json.Unmarshal(data, &last) == nil && last.Width >= minWindowWidth && last.Height >= minWindowHeight && last.Width <= 32767 && last.Height <= 32767 {
			last.Maximized = last.Maximized && !windowed
			return last
		}
	}
	return state
}

func (a *workspace) captureWindowState() {
	width, height, scale := a.w.Size()
	if scale <= 0 || width <= 0 || height <= 0 {
		return
	}
	wasMaximized := a.lastWindow.Maximized
	a.lastWindow.Maximized = a.w.Maximized()
	if saved := a.startupRestore; saved != nil {
		if a.lastWindow.Maximized {
			a.lastWindow.Width, a.lastWindow.Height = saved.Width, saved.Height
			return
		}
		if wasMaximized {
			a.startupRestore = nil
			a.lastWindow.Width, a.lastWindow.Height = saved.Width, saved.Height
			a.w.SetSize(saved.Width, saved.Height)
			return
		}
	}
	if !a.lastWindow.Maximized {
		w, h := int(math.Round(float64(float32(width)/scale))), int(math.Round(float64(float32(height)/scale)))
		if w >= minWindowWidth && h >= minWindowHeight {
			a.lastWindow.Width, a.lastWindow.Height = w, h
		}
	}
}

func (a *workspace) saveWindowState() {
	if runningDataDir == "" || a.w == nil {
		return
	}
	a.captureWindowState()
	if a.lastWindow.Width == 0 {
		return
	}
	data, err := json.Marshal(a.lastWindow)
	if err == nil {
		err = writeAtomic(filepath.Join(runningDataDir, "window.json"), bytes.NewReader(data))
	}
	if err != nil {
		zap.L().Warn("保存窗口状态失败", zap.Error(err))
	}
}
