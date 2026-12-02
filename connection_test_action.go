package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func testConnection(parent context.Context, p Profile, language string) string {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, connectionLocale{}, language)
	switch p.Protocol {
	case "串口":
		port, err := openSerial(p)
		if err != nil {
			return err.Error()
		}
		port.Close()
		return localize(language, "串口已成功打开")
	case "SFTP", "FTP":
		files, err := connectFileTransfer(ctx, p, nil, true)
		if err == nil {
			defer files.Close()
			_, err = files.Getwd()
		}
		if err != nil {
			return fmt.Sprintf(localize(language, "%s连接失败：%s"), p.Protocol, localize(language, err.Error()))
		}
		return fmt.Sprintf(localize(language, "%s目录访问成功"), p.Protocol)
	case "SSH", "Mosh":
		if p.nativeSSH() {
			conn, _, err := nativeSSHConnect(ctx, p, false, true)
			if err != nil {
				return fmt.Sprintf(localize(language, "SSH登录未验证：%s"), localize(language, err.Error()))
			}
			conn.Close()
			return localize(language, "SSH登录成功")
		}
		args, err := connectionArgs(ctx, p)
		if err != nil {
			return err.Error()
		}
		args = append([]string{"-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=6"}, args...)
		cmd := exec.CommandContext(ctx, "ssh", append(args, "-T", "--", p.Address, "exit 0")...)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		var msg strings.Builder
		cmd.Stderr = &boundedText{dst: &msg, left: 2048}
		if err = cmd.Run(); err != nil {
			return fmt.Sprintf(localize(language, "SSH登录未验证：%s"), strings.TrimSpace(msg.String()))
		}
		return localize(language, "SSH登录成功")
	default:
		dial, closeRoute, err := hostDialer(ctx, p, true)
		if err != nil {
			return err.Error()
		}
		defer closeRoute()
		c, err := dial(ctx, "tcp", net.JoinHostPort(p.Address, strconv.Itoa(p.Port)))
		if err != nil {
			return err.Error()
		}
		c.Close()
		return fmt.Sprintf(localize(language, "%s端口可达"), p.Protocol)
	}
}
