package sshconn

import (
	"errors"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func newProxyProcess(line string) (*exec.Cmd, error) {
	first := strings.TrimLeft(line, " \t")
	var executable string
	if strings.HasPrefix(first, "\"") {
		executable, _, _ = strings.Cut(first[1:], "\"")
	} else {
		end := strings.IndexAny(first, " \t")
		if end < 0 {
			end = len(first)
		}
		executable = first[:end]
	}
	if executable == "" {
		return nil, errors.New("proxy command names no executable")
	}
	cmd := exec.Command(executable)
	isolateProcess(cmd)
	cmd.SysProcAttr.CmdLine = line
	return cmd, nil
}

func isolateProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func newKillJob() windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	var settings windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	settings.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&settings)), uint32(unsafe.Sizeof(settings)))
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}
func addProcessToJob(job windows.Handle, pid int) error {
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_SET_QUOTA, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return windows.AssignProcessToJobObject(job, handle)
}
func startChildGroup(cmd *exec.Cmd) (childGroup, error) {
	job := newKillJob()
	if err := cmd.Start(); err != nil {
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		return childGroup{}, err
	}
	if job != 0 && addProcessToJob(job, cmd.Process.Pid) == nil {
		var once sync.Once
		closeJob := func() { once.Do(func() { _ = windows.CloseHandle(job) }) }
		return childGroup{kill: closeJob, release: closeJob}, nil
	}
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
	return childGroup{kill: func() { _ = cmd.Process.Kill() }, release: func() {}}, nil
}
