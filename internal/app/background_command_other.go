//go:build !windows

package app

import (
	"context"
	"os/exec"
)

func backgroundCommand(ctx context.Context, program string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, program, args...)
}
