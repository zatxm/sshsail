//go:build !windows

package app

import (
	"context"
	"os/exec"
	"syscall"
)

func zCodeCommand(ctx context.Context, path string, args []string) (*exec.Cmd, error) {
	cmd := backgroundCommand(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd, nil
}

func runZCodeCommand(cmd *exec.Cmd) error { return cmd.Run() }
