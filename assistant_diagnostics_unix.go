//go:build !windows

package main

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

func localDiagnostic(ctx context.Context, name string) (string, error) {
	var cmd *exec.Cmd
	switch name {
	case "utc_time":
		return time.Now().UTC().Format(time.RFC3339), nil
	case "uptime":
		cmd = exec.CommandContext(ctx, "/usr/bin/uptime")
	case "disk_free":
		cmd = exec.CommandContext(ctx, "/bin/df", "-h", "/")
	default:
		return "", errors.New("助手请求了不支持的工具")
	}
	out, err := cmd.Output()
	return string(out), err
}
