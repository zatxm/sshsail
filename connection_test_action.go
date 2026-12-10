package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

func testConnection(parent context.Context, p Profile, language string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, connectionLocale{}, language)
	switch p.Protocol {
	case "ADB":
		if err := checkADB(ctx, p.Address); err != nil {
			return "", err
		}
		return localize(language, "ADB设备已连接"), nil
	case "串口":
		port, err := openSerial(p)
		if err != nil {
			return "", err
		}
		port.Close()
		return localize(language, "串口已成功打开"), nil
	case "SFTP", "FTP":
		files, err := connectFileTransfer(ctx, p, nil, true)
		if err == nil {
			defer files.Close()
			_, err = files.Getwd()
		}
		if err != nil {
			return "", fmt.Errorf(localize(language, "%s连接失败：%s"), p.Protocol, localize(language, err.Error()))
		}
		return fmt.Sprintf(localize(language, "%s目录访问成功"), p.Protocol), nil
	case "SSH", "Mosh":
		if p.nativeSSH() {
			conn, _, err := nativeSSHConnect(ctx, p, false, true)
			if err != nil {
				return "", fmt.Errorf(localize(language, "SSH登录未验证：%s"), localize(language, err.Error()))
			}
			conn.Close()
			return localize(language, "SSH登录成功"), nil
		}
		args, err := connectionArgs(ctx, p)
		if err != nil {
			return "", err
		}
		args = append([]string{"-o", "StrictHostKeyChecking=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=6"}, args...)
		cmd := backgroundSSH(ctx, append(args, "-T", "--", p.Address, "exit 0")...)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		var msg strings.Builder
		cmd.Stderr = &boundedText{dst: &msg, left: 2048}
		if err = cmd.Run(); err != nil {
			if msg.Len() == 0 {
				return "", err
			}
			return "", fmt.Errorf(localize(language, "SSH登录未验证：%s"), strings.TrimSpace(msg.String()))
		}
		return localize(language, "SSH登录成功"), nil
	default:
		dial, closeRoute, err := hostDialer(ctx, p, true)
		if err != nil {
			return "", err
		}
		defer closeRoute()
		c, err := dial(ctx, "tcp", net.JoinHostPort(p.Address, strconv.Itoa(p.Port)))
		if err != nil {
			return "", err
		}
		c.Close()
		return fmt.Sprintf(localize(language, "%s端口可达"), p.Protocol), nil
	}
}
