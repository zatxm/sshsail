package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func adbProgram() (string, error) {
	if path, err := exec.LookPath("adb"); err == nil {
		return path, nil
	}
	name := "adb"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, variable := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if root := os.Getenv(variable); filepath.IsAbs(root) {
			if path, err := exec.LookPath(filepath.Join(root, "platform-tools", name)); err == nil {
				return path, nil
			}
		}
	}
	return "", errors.New("找不到adb，请安装Android SDK Platform-Tools")
}

func validateADBTarget(target string) error {
	if hostName.MatchString(target) {
		return nil
	}
	host, port, err := net.SplitHostPort(target)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || !hostName.MatchString(host) && net.ParseIP(host) == nil {
		return errors.New("请输入ADB设备序列号或主机:端口")
	}
	return nil
}

func adbOutput(ctx context.Context, program string, args ...string) (string, error) {
	var output strings.Builder
	w := &boundedText{dst: &output, left: 32 << 10}
	cmd := backgroundCommand(ctx, program, args...)
	cmd.Stdout, cmd.Stderr = w, w
	err := cmd.Run()
	value := strings.TrimSpace(output.String())
	if err != nil && value != "" {
		return value, fmt.Errorf("ADB: %s", value)
	}
	return value, err
}

func adbDevices(ctx context.Context) ([]string, error) {
	program, err := adbProgram()
	if err != nil {
		return nil, err
	}
	output, err := adbOutput(ctx, program, "devices")
	if err != nil {
		return nil, err
	}
	var devices []string
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == "device" && validateADBTarget(fields[0]) == nil {
			devices = append(devices, fields[0])
		}
	}
	return devices, nil
}

func checkADB(ctx context.Context, target string) error {
	if err := validateADBTarget(target); err != nil {
		return err
	}
	program, err := adbProgram()
	if err != nil {
		return err
	}
	if _, _, err := net.SplitHostPort(target); err == nil {
		if _, err := adbOutput(ctx, program, "connect", target); err != nil {
			return err
		}
	}
	state, err := adbOutput(ctx, program, "-s", target, "get-state")
	if err != nil {
		return err
	}
	if state != "device" {
		return errors.New("ADB设备未上线，请确认设备已授权调试")
	}
	return nil
}

func (a *workspace) openADB(p Profile) {
	a.notice(a.trf("正在连接%s…", p.Address))
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 12*time.Second)
		defer cancel()
		err := checkADB(ctx, p.Address)
		a.post(func() {
			if err != nil {
				a.problem(errors.New(a.tr(err.Error())))
				return
			}
			a.notice("")
			a.openTerm(&p)
		})
	}()
}

func (a *workspace) startADBMirror(ctx context.Context, target string) error {
	program, err := exec.LookPath("scrcpy")
	if err != nil {
		return errors.New("找不到scrcpy，请安装后再打开屏幕镜像")
	}
	cmd := backgroundCommand(ctx, program, "-s", target)
	var output strings.Builder
	cmd.Stderr = &boundedText{dst: &output, left: 2048}
	if path, err := adbProgram(); err == nil {
		cmd.Env = append(os.Environ(), "ADB="+path)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			message := strings.TrimSpace(output.String())
			if message == "" {
				message = err.Error()
			}
			a.post(func() { a.noticeError(message) })
		}
	}()
	return nil
}
