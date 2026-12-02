package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func applyAppInstaller(path, executable, latest, _ string) (bool, error) {
	if strings.HasSuffix(path, ".tar.gz") {
		return false, updatePortableExecutable(path, executable, latest)
	}
	program, args := linuxUpdateInstaller(path)
	if program == "" {
		return false, errors.New("此系统没有适用的安装工具，请手动安装已下载的安装包。")
	}
	if os.Geteuid() != 0 {
		args = append([]string{program}, args...)
		program = "/usr/bin/pkexec"
	}
	if err := runUpdateInstaller(program, args...); err != nil {
		return false, err
	}
	return false, verifyUpdatedExecutable(executable, latest)
}

func linuxUpdateInstaller(path string) (string, []string) {
	switch {
	case strings.HasSuffix(path, ".deb"):
		return "/usr/bin/apt-get", []string{"--yes", "--no-remove", "install", path}
	case strings.HasSuffix(path, ".rpm"):
		if _, err := os.Stat("/usr/bin/zypper"); err == nil {
			return "/usr/bin/zypper", []string{"--non-interactive", "install", "--allow-unsigned-rpm", "--no-recommends", path}
		}
		return "/usr/bin/dnf", []string{"--assumeyes", "install", path}
	case strings.HasSuffix(path, ".pkg.tar.zst"):
		return "/usr/bin/pacman", []string{"--noconfirm", "--upgrade", path}
	default:
		return "", nil
	}
}

func updatePortableExecutable(archive, executable, latest string) error {
	input, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer input.Close()
	gz, err := gzip.NewReader(input)
	if err != nil {
		return err
	}
	defer gz.Close()
	stream := tar.NewReader(gz)
	entry := strings.TrimSuffix(filepath.Base(archive), ".tar.gz") + "/bin/sshsail"
	for {
		header, err := stream.Next()
		if err == io.EOF {
			return errors.New("便携安装包缺少SshSail可执行文件")
		}
		if err != nil {
			return err
		}
		if header.Name != entry {
			continue
		}
		if header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > maxUpdateSize {
			return errors.New("便携安装包中的可执行文件无效")
		}
		break
	}
	output, err := os.CreateTemp(filepath.Dir(executable), ".sshsail-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(output.Name())
	_, err = io.Copy(output, stream)
	if err := errors.Join(err, output.Close()); err != nil {
		return err
	}
	if err := os.Chmod(output.Name(), 0755); err != nil {
		return err
	}
	if err := verifyUpdatedExecutable(output.Name(), latest); err != nil {
		return err
	}
	return os.Rename(output.Name(), executable)
}
