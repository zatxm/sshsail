//go:build !darwin

package app

import (
	"os"
	"path/filepath"
	"runtime"
)

func openNotebookEmojiSource() notebookEmojiSource {
	paths := []string{
		"/usr/share/fonts/truetype/noto/NotoColorEmoji.ttf",
		"/usr/share/fonts/noto/NotoColorEmoji.ttf",
		"/usr/share/fonts/google-noto-emoji/NotoColorEmoji.ttf",
	}
	if runtime.GOOS == "android" {
		paths = []string{"/system/fonts/NotoColorEmoji.ttf"}
	} else if runtime.GOOS == "windows" {
		root := os.Getenv("WINDIR")
		if root == "" {
			root = `C:\Windows`
		}
		paths = []string{filepath.Join(root, "Fonts", "seguiemj.ttf")}
	}
	for _, path := range paths {
		if file, err := os.Open(path); err == nil {
			if font := readNotebookEmojiFont(file); font != nil {
				return font
			}
			file.Close()
		}
	}
	return nil
}
