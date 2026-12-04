package main

import (
	"encoding/base64"
	"encoding/binary"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/aymanbagabas/go-pty"
)

func nativeTitleState(_ pty.Pty, pid int) func() (string, []string) {
	created, _ := processStarted(uint32(pid))
	return func() (string, []string) { args, _ := windowsForeground(uint32(pid), created); return "", args }
}

func nativePasswordReady(pty.Pty) func() bool { return nil }

// Report the filesystem directory after the user's normal prompt runs.
func localShellOptions(args, env []string) ([]string, []string) {
	switch strings.ToLower(filepath.Base(args[0])) {
	case "powershell.exe", "pwsh.exe":
		script := "$global:__SshSailPrompt=$function:prompt; function global:prompt { $original=$global:__SshSailPrompt.Invoke(); if ($pwd.Provider.Name -eq 'FileSystem') { [Console]::Write(([string][char]27)+']9;9;'+$pwd.ProviderPath+[char]7) }; $original }"
		units := utf16.Encode([]rune(script))
		buf := make([]byte, 2*len(units))
		for i, code := range units {
			binary.LittleEndian.PutUint16(buf[2*i:], code)
		}
		args = append(args, "-NoExit", "-EncodedCommand", base64.StdEncoding.EncodeToString(buf))
	case "cmd.exe":
		prompt := "$P$G"
		for i, entry := range env {
			if key, v, ok := strings.Cut(entry, "="); ok && strings.EqualFold(key, "PROMPT") {
				prompt = v
				env = append(env[:i], env[i+1:]...)
				break
			}
		}
		env = append(env, "PROMPT=$e]9;9;$P$e\\"+prompt)
	}
	return args, env
}
