//go:build !windows

package sshconn

import (
	"os/exec"
	"sync"
	"syscall"
)

func newProxyProcess(line string) (*exec.Cmd, error) {
	cmd := exec.Command("/bin/sh", "-c", "exec "+line)
	isolateProcess(cmd)
	return cmd, nil
}

func isolateProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func startChildGroup(cmd *exec.Cmd) (childGroup, error) {
	if err := cmd.Start(); err != nil {
		return childGroup{}, err
	}
	pid := cmd.Process.Pid
	var lock sync.Mutex
	active := true
	return childGroup{
		kill: func() {
			lock.Lock()
			defer lock.Unlock()
			if active {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		},
		release: func() {
			lock.Lock()
			active = false
			lock.Unlock()
		},
	}, nil
}
