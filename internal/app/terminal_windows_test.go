package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsPTYLaunchesExecutableFromPATH(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, cliLaunchKey{}, &cliLaunch{Args: []string{"cmd", "/d", "/c", "echo", "sshsail-path-ok"}})
	link, err := openLine(ctx, nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer link.close()
	var output strings.Builder
	err = link.read(func(chunk []byte) bool {
		output.Write(chunk)
		return true
	})
	if err != nil || !strings.Contains(output.String(), "sshsail-path-ok") {
		t.Fatalf("shell output %q, error %v", output.String(), err)
	}
}

func TestWindowsLocalTerminalUsesSystemCMD(t *testing.T) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("COMSPEC", "powershell.exe")
	args, _, err := ptyCommand(t.Context(), nil)
	if err != nil || !slices.Equal(args, []string{filepath.Join(dir, "cmd.exe")}) {
		t.Fatalf("unexpected local shell %q: %v", args, err)
	}
	const prefix = "PROMPT=$e]9;9;$P$e\\"
	if env := localShellEnv(nil); !slices.Equal(env, []string{prefix + "$P$G"}) {
		t.Fatal(env)
	}
	env := localShellEnv([]string{"A=B", "Prompt=$T $G"})
	if !slices.Equal(env, []string{"A=B", prefix + "$T $G"}) {
		t.Fatal(env)
	}
}
