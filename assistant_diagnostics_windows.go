package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

func localDiagnostic(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch name {
	case "utc_time":
		return time.Now().UTC().Format(time.RFC3339), nil
	case "uptime":
		return windows.DurationSinceBoot().Round(time.Second).String(), nil
	case "disk_free":
		dir, err := windows.GetSystemWindowsDirectory()
		if err != nil {
			return "", err
		}
		ptr, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			return "", err
		}
		var available, total, free uint64
		if err = windows.GetDiskFreeSpaceEx(ptr, &available, &total, &free); err != nil {
			return "", err
		}
		return fmt.Sprintf("%d bytes available of %d", available, total), nil
	}
	return "", errors.New("助手请求了不支持的工具")
}
