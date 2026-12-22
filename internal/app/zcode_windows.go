package app

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func zCodeCommand(ctx context.Context, path string, args []string) (*exec.Cmd, error) {
	if strings.EqualFold(filepath.Ext(path), ".exe") {
		return backgroundCommand(ctx, path, args...), nil
	}
	// npm installs .cmd launchers. Only fixed arguments and quoted paths can
	// enter cmd.exe. Task and conversation text always travel on stdin.
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	cmd := backgroundCommand(ctx, filepath.Join(dir, "cmd.exe"))
	line := `cmd.exe /d /v:off /s /c "`
	for _, arg := range append([]string{path}, args...) {
		if strings.ContainsAny(arg, "\r\n\"%!") {
			return nil, errors.New("请选择可执行文件")
		}
		line += "\"" + arg + "\" "
	}
	cmd.SysProcAttr.CmdLine = line + `"`
	return cmd, nil
}

// Terminate launcher children as well as the CLI when a task is stopped.
func runZCodeCommand(cmd *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, proc)
		windows.CloseHandle(proc)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	return cmd.Wait()
}
