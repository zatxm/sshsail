package app

import (
	"path/filepath"
	"strings"

	"github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/windows"
)

func shell() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cmd.exe"), nil
}

func nativeTitleState(_ pty.Pty, pid int) func() (string, []string) {
	created, _ := processStarted(uint32(pid))
	return func() (string, []string) { args, _ := windowsForeground(uint32(pid), created); return "", args }
}

func nativePasswordReady(pty.Pty) func() bool { return nil }

// Report the working directory before CMD draws the user's prompt.
func localShellEnv(env []string) []string {
	const prefix = "PROMPT=$e]9;9;$P$e\\"
	for i, entry := range env {
		if key, value, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, "PROMPT") {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+"$P$G")
}
