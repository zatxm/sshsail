//go:build darwin || windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/aymanbagabas/go-pty"
)

func shell() string {
	if runtime.GOOS == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe", "cmd.exe"} {
			if p, e := exec.LookPath(name); e == nil {
				return p
			}
		}
		return "cmd.exe"
	}
	if s := os.Getenv("SHELL"); filepath.IsAbs(s) {
		return s
	}
	return "/bin/zsh"
}
func (l *lineLink) startPTY(p *Profile, cols, rows int) error {
	args, err := ptyCommand(l.ctx, p)
	if err != nil {
		return err
	}
	program := args[0]
	if runtime.GOOS == "windows" && !filepath.IsAbs(program) {
		// ConPTY's command runner treats bare names as relative to the
		// current directory. Resolve PATH before passing it the executable.
		program, err = exec.LookPath(program)
		if err != nil {
			return err
		}
		program, err = filepath.Abs(program)
		if err != nil {
			return err
		}
	}
	pt, err := pty.New()
	if err != nil {
		return err
	}
	l.file = pt
	l.windowsPTY = runtime.GOOS == "windows"
	l.setSize = func(c, r int) { _ = pt.Resize(c, r) }
	l.resize(cols, rows)
	env := os.Environ()
	login, _ := l.ctx.Value(cliLaunchKey{}).(*cliLaunch)
	if login != nil {
		env = login.Env
	} else if p == nil {
		args, env = localShellOptions(args, env)
	}
	cmd := pt.CommandContext(l.ctx, program, args[1:]...)
	if login != nil {
		cmd.Dir = login.Dir
	}
	cmd.Env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	if err = cmd.Start(); err != nil {
		return err
	}
	if u, ok := pt.(pty.UnixPty); ok {
		_ = u.Slave().Close()
	}
	if p == nil {
		l.localState = nativeTitleState(pt, cmd.Process.Pid)
		l.passwordReady = nativePasswordReady(pt)
	}
	l.wait = make(chan error, 1)
	go func() {
		l.wait <- cmd.Wait()
		time.AfterFunc(250*time.Millisecond, l.closeFile)
	}()
	return nil
}
