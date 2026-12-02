package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/filelock"
)

const polkitUnlockAction = "io.github.zatxm.sshsail.unlock"
const pkcheck = "/usr/bin/pkcheck"

func verificationProgram() string {
	var path string
	switch runtime.GOOS {
	case "linux":
		if _, err := os.Stat("/usr/share/polkit-1/actions/" + polkitUnlockAction + ".policy"); err == nil {
			if f, err := os.Stat(pkcheck); err == nil && f.Mode().IsRegular() && f.Mode().Perm()&0111 != 0 {
				return pkcheck
			}
		}
		path = "/usr/bin/fprintd-verify"
	case "darwin":
		path = "/usr/bin/osascript"
	case "windows":
		path = filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	}
	if f, e := os.Stat(path); e == nil && f.Mode().IsRegular() {
		return path
	}
	return ""
}
func verifyDevice(ctx context.Context) error {
	program := verificationProgram()
	if program == "" {
		return errors.New("本机无法使用系统验证")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var args []string
	switch runtime.GOOS {
	case "linux":
		if program == pkcheck {
			return verifyPolkit(ctx, program)
		}
		u, e := user.Current()
		if e != nil {
			return e
		}
		args = []string{u.Username}
	case "darwin":
		args = []string{"-l", "JavaScript", "-e", `ObjC.import("LocalAuthentication"); ObjC.import("Foundation");
var la=$.LAContext.alloc.init, done=false, success=false;
la.evaluatePolicyLocalizedReasonReply(1,"Unlock SshSail",function(ok,err){success=(ok===true || ok===1);done=true});
while(!done){$.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.1))}
if (!success) throw Error("Authentication failed"); "VERIFIED";`}
	case "windows":
		args = []string{"-NoProfile", "-NonInteractive", "-Command", `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$t=[Windows.Security.Credentials.UI.UserConsentVerifier,Windows.Security.Credentials.UI,ContentType=WindowsRuntime]
$r=[Windows.Security.Credentials.UI.UserConsentVerificationResult,Windows.Security.Credentials.UI,ContentType=WindowsRuntime]
$m=[System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.IsGenericMethod -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name.StartsWith('IAsyncOperation') -and $_.GetGenericArguments().Count -eq 1 } | Select-Object -First 1
$task=$m.MakeGenericMethod($r).Invoke($null,@($t::RequestVerificationAsync('Unlock SshSail')))
$task.Wait()
if ($task.Result -ne $r::Verified) { exit 1 }
Write-Output VERIFIED`}
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, e := cmd.Output()
	if e == nil {
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if runtime.GOOS == "linux" && line == "Verify result: verify-match (done)" || runtime.GOOS != "linux" && line == "VERIFIED" {
				return nil
			}
		}
	}
	return errors.New("系统验证未通过")
}

func verifyPolkit(ctx context.Context, program string) error {
	// pkcheck binds the request to the process start time and real UID as well as the PID.
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return errors.New("本机无法使用系统验证")
	}
	end := bytes.LastIndexByte(stat, ')')
	fields := bytes.Fields(stat[end+1:])
	if end < 0 || len(fields) <= 19 {
		return errors.New("本机无法使用系统验证")
	}
	// The fields following the command name start at field 3; starttime is field 22.
	subject := fmt.Sprintf("%d,%s,%d", os.Getpid(), fields[19], os.Getuid())
	args := []string{"--action-id", polkitUnlockAction, "--process", subject}
	// A silent grant (for example, a site-wide rule) does not authenticate the user.
	err = exec.CommandContext(ctx, program, args...).Run()
	var exit *exec.ExitError
	if err == nil {
		return errors.New("系统策略跳过了身份验证，请使用主密码")
	}
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		return errors.New("本机无法使用系统验证")
	}
	err = exec.CommandContext(ctx, program, append(args, "--allow-user-interaction")...).Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("系统验证超时，请重试")
	}
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 2:
			return errors.New("无法打开系统验证窗口，请使用主密码")
		case 3:
			return errors.New("已取消系统验证")
		}
	}
	if err != nil || ctx.Err() != nil {
		return errors.New("系统验证未通过")
	}
	return nil
}

func (g *appGuard) setDevice(current, epoch string, on bool) error {
	lock, e := filelock.Acquire(g.file+".lock", filelock.Write)
	if e != nil {
		return e
	}
	defer lock.Close()
	r, e := loadLock(g.file)
	if e != nil {
		return e
	}
	if r.Epoch != epoch || !verifies(r, current) {
		return errors.New("主密码错误")
	}
	r.System = on
	b, e := json.Marshal(r)
	if e == nil {
		e = writeAtomic(g.file, bytes.NewReader(b))
	}
	if e == nil {
		g.record = r
	}
	return e
}
