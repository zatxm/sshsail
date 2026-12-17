package app

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	x "github.com/jezek/xgb/xproto"
	"golang.org/x/sys/unix"
)

const restartFDEnv = "SSHSAIL_RESTART_HANDOFF"

// Ubuntu Dock animates the removal of an app's last window. Keep it mapped
// until the new process has a viewable window of the same desktop class.
func (a *workspace) beginRestart(path string) error {
	if a.restartPipe != nil {
		return nil
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return err
	}
	parent, child := os.NewFile(uintptr(pair[0]), "restart parent"), os.NewFile(uintptr(pair[1]), "restart child")
	defer child.Close()
	cmd := exec.Command(path, os.Args[1:]...)
	cmd.Env = append(os.Environ(), restartFDEnv+"=3")
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		parent.Close()
		return err
	}
	a.restartPipe = parent
	go func() {
		var ready [1]byte
		err := parent.SetReadDeadline(time.Now().Add(20 * time.Second))
		if err == nil {
			_, err = io.ReadFull(parent, ready[:])
		}
		if err == nil && ready[0] == 1 {
			_ = cmd.Process.Release()
			a.post(a.app.Quit)
			return
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		a.post(func() {
			parent.Close()
			a.restartPipe = nil
			a.noticeError("重启应用失败")
		})
	}()
	return nil
}

// Claim the inherited socket before any process can inherit it from this workspace.
func previousWorkspace() *os.File {
	if os.Getenv(restartFDEnv) != "3" {
		return nil
	}
	os.Unsetenv(restartFDEnv)
	unix.CloseOnExec(3)
	return os.NewFile(3, "previous workspace")
}

// Wait for the old workspace to release sessions and services before opening
// a shell or binding the MCP listener in the replacement.
func (d *desktop) finishRestart(parent *os.File) error {
	if err := d.awaitViewable(); err != nil {
		parent.Close()
		return err
	}
	return handOff(parent)
}

func (d *desktop) awaitViewable() error {
	deadline := time.Now().Add(15 * time.Second)
	for {
		attr, err := x.GetWindowAttributes(d.c, d.window).Reply()
		if err != nil {
			return err
		}
		if attr.MapState == x.MapStateViewable {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("新窗口未显示")
		}
		time.Sleep(16 * time.Millisecond)
	}
}

// handOff reports that this window is visible, then waits for the previous
// workspace to release its sessions and exit.
func handOff(parent *os.File) error {
	defer parent.Close()
	if _, err := parent.Write([]byte{1}); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, parent)
	return err
}
