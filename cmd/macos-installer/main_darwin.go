package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ncruces/zenity"
	"golang.org/x/sys/unix"
)

var title = zenity.Title("安装SshSail")

func main() {
	if err := install(); err != nil && !errors.Is(err, zenity.ErrCanceled) {
		_ = zenity.Error(err.Error(), title)
		os.Exit(1)
	}
}

func install() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	contents := filepath.Dir(filepath.Dir(exe))
	source := filepath.Join(contents, "Resources", "SshSail.app")
	if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
		// The pkg embeds the assistant in SshSail.app/Contents/Helpers.
		source = filepath.Join(contents, "..", "..", "..", "..")
	}
	bin := filepath.Join("Contents", "MacOS", "sshsail")
	out, err := exec.Command(filepath.Join(source, bin), "--print-data-dir").Output()
	if err != nil {
		return fmt.Errorf("读取当前数据目录失败：%w", err)
	}
	data := strings.TrimSuffix(string(out), "\n")
	parent, err := zenity.SelectFile(zenity.Title("选择SshSail.app的安装位置"), zenity.Directory(), zenity.Filename("/Applications/"))
	if err != nil {
		return err
	}
	err = zenity.Question("用户数据和日志将保存到\n"+data, title, zenity.OKLabel("使用此目录"), zenity.ExtraButton("选择其他目录…"))
	if errors.Is(err, zenity.ErrExtraButton) {
		data, err = zenity.SelectFile(zenity.Title("选择用户数据和日志目录"), zenity.Directory())
	}
	if err != nil {
		return err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(source, parent); err != nil || filepath.IsLocal(rel) {
		return errors.New("请选择SshSail.app外部的安装位置")
	}
	target := filepath.Join(parent, "SshSail.app")
	resolvedData, err := filepath.EvalSymlinks(data)
	if errors.Is(err, os.ErrNotExist) {
		resolvedData = data
	} else if err != nil {
		return err
	}
	rel, err := filepath.Rel(target, resolvedData)
	if err != nil || filepath.IsLocal(rel) {
		return errors.New("请选择SshSail.app外部的数据目录")
	}
	setData := func() error {
		out, err := exec.Command(filepath.Join(target, bin), "--set-data-dir", data).CombinedOutput()
		if err != nil {
			return fmt.Errorf("设置数据目录失败：%s %w", out, err)
		}
		return nil
	}
	if target == source {
		if err := setData(); err != nil {
			return err
		}
		return zenity.Info("用户数据目录："+data, title)
	}
	flags := uint32(unix.RENAME_EXCL)
	if info, err := os.Lstat(target); err == nil {
		id, err := exec.Command("/usr/libexec/PlistBuddy", "-c", "Print :CFBundleIdentifier", filepath.Join(target, "Contents", "Info.plist")).Output()
		if !info.IsDir() || err != nil || strings.TrimSpace(string(id)) != "io.github.zatxm.SshSail" {
			return fmt.Errorf("安装位置已有其他文件：%s", target)
		}
		if err := zenity.Question("更新现有SshSail？\n"+target, title, zenity.OKLabel("更新")); err != nil {
			return err
		}
		flags = unix.RENAME_SWAP
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".sshsail-install-*")
	if err != nil {
		return fmt.Errorf("无法写入应用目录：%w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(stage)
		}
	}()
	bundle := filepath.Join(stage, "SshSail.app")
	if err := exec.Command("/usr/bin/ditto", source, bundle).Run(); err != nil {
		return fmt.Errorf("复制应用失败：%w", err)
	}
	if err := unix.RenameatxNp(unix.AT_FDCWD, bundle, unix.AT_FDCWD, target, flags); err != nil {
		return err
	}
	if err := setData(); err != nil {
		if rollback := unix.RenameatxNp(unix.AT_FDCWD, target, unix.AT_FDCWD, bundle, flags); rollback != nil {
			cleanup = false
			return fmt.Errorf("无法完成安装，请检查 %s：%w", stage, errors.Join(err, rollback))
		}
		return err
	}
	return zenity.Info("安装完成\n\n应用："+target+"\n数据："+data, title)
}
