package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func removeAppInstaller(path string) {
	if path != "" {
		_ = os.Remove(path)
		_ = os.Remove(filepath.Dir(path))
	}
}

func verifyUpdatedExecutable(executable, latest string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, executable, "--version").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(output)) != appName+" "+latest {
		return errors.New("安装后的版本与更新版本不符")
	}
	return nil
}

func runUpdateInstaller(program string, args ...string) error {
	// Once a package transaction starts, let the system finish it even if the window closes.
	log, err := os.CreateTemp("", "sshsail-installer-*.log")
	if err != nil {
		return err
	}
	defer os.Remove(log.Name())
	defer log.Close()
	cmd := exec.Command(program, args...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		if stat, statErr := log.Stat(); statErr == nil {
			const limit = 1024
			tail, _ := io.ReadAll(io.NewSectionReader(log, max(0, stat.Size()-limit), limit))
			if message := strings.TrimSpace(string(tail)); message != "" {
				return fmt.Errorf("%w：%s", err, message)
			}
		}
		return err
	}
	return nil
}
