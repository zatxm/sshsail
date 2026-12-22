package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Only consider the active, registered OpenAI extension, not obsolete
// binaries left in other VS Code extension directories after updates.
func zCodeExtensionCodex() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if arch == "" {
		return ""
	}
	name := "codex"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range []string{".vscode", ".vscode-insiders", ".vscode-server"} {
		root := filepath.Join(home, dir, "extensions")
		var entries []struct {
			Identifier       struct{ ID string }
			RelativeLocation string
		}
		b, err := os.ReadFile(filepath.Join(root, "extensions.json"))
		if err != nil || json.Unmarshal(b, &entries) != nil {
			continue
		}
		for _, entry := range entries {
			folder := entry.RelativeLocation
			if entry.Identifier.ID != "openai.chatgpt" || !strings.HasPrefix(folder, "openai.chatgpt-") || filepath.Base(folder) != folder {
				continue
			}
			bin := filepath.Join(root, folder, "bin", runtime.GOOS+"-"+arch, name)
			if path := zCodeExecutable(bin); path != "" {
				return path
			}
		}
	}
	return ""
}

func zCodeCodexVersion(ctx context.Context, path, dir string) ([3]uint64, bool) {
	var zero [3]uint64
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd, err := zCodeCommand(ctx, path, []string{"--version"})
	if err != nil {
		return zero, false
	}
	cmd.Dir = dir
	cmd.Env = zCodeEnv(cmd, path)
	cmd.WaitDelay = time.Second
	out := zCodeOutput{cancel: cancel, limit: 1024}
	cmd.Stdout = &out
	if runZCodeCommand(cmd) != nil || out.overflow {
		return zero, false
	}
	fields := strings.Fields(out.data.String())
	if len(fields) < 2 || fields[0] != "codex-cli" {
		return zero, false
	}
	base, _, _ := strings.Cut(fields[1], "-")
	v, err := updateVersion(base)
	return v, err == nil
}

func newerCodex(ctx context.Context, primary, extension string) string {
	dir, err := os.MkdirTemp("", "sshsail-version-*")
	if err != nil {
		return primary
	}
	defer os.RemoveAll(dir)
	v, ok := zCodeCodexVersion(ctx, extension, dir)
	if !ok {
		return primary
	}
	original, ok := zCodeCodexVersion(ctx, primary, dir)
	if !ok || slices.Compare(v[:], original[:]) > 0 {
		return extension
	}
	return primary
}
