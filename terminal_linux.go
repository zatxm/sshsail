package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func shell() string {
	if sh := os.Getenv("SHELL"); filepath.IsAbs(sh) {
		return sh
	}
	return "/bin/sh"
}

func controlTTY(f *os.File, apply func(int) error) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var op error
	if err = rc.Control(func(fd uintptr) { op = apply(int(fd)) }); err != nil {
		return err
	}
	return op
}

func serialStatus(file io.ReadWriteCloser) error {
	return controlTTY(file.(*os.File), func(fd int) error {
		_, err := unix.IoctlGetTermios(fd, unix.TCGETS2)
		return err
	})
}

func (l *lineLink) startPTY(p *Profile, cols, rows int) error {
	args, err := ptyCommand(l.ctx, p)
	if err != nil {
		return err
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	l.file = master
	var number int
	err = controlTTY(master, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return err
		}
		var err error
		number, err = unix.IoctlGetInt(fd, unix.TIOCGPTN)
		return err
	})
	if err != nil {
		return err
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	defer slave.Close()
	cmd := exec.CommandContext(l.ctx, args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	env := os.Environ()
	if login, _ := l.ctx.Value(cliLaunchKey{}).(*cliLaunch); login != nil {
		env = login.Env
		cmd.Dir = login.Dir
	}
	cmd.Env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	l.setSize = func(cols, rows int) {
		_ = controlTTY(master, func(fd int) error {
			return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(cols), Row: uint16(rows)})
		})
	}
	l.resize(cols, rows)
	if err = cmd.Start(); err != nil {
		return err
	}
	if p == nil {
		l.localState = unixTitleState(master, cmd.Process.Pid)
		l.passwordReady = func() bool {
			var foreground int
			err := controlTTY(master, func(fd int) error {
				mode, err := unix.IoctlGetTermios(fd, unix.TCGETS)
				if err != nil {
					return err
				}
				if mode.Lflag&unix.ECHO != 0 {
					return unix.EINVAL
				}
				foreground, err = unix.IoctlGetInt(fd, unix.TIOCGPGRP)
				return err
			})
			return err == nil && foreground > 0 && isPrivilegedSudo(foreground)
		}
	}
	l.wait = make(chan error, 1)
	go func() {
		l.wait <- cmd.Wait()
		// Drain trailing output before closing even if a descendant holds the slave.
		_ = master.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	}()
	return nil
}

func openSerial(p Profile) (*os.File, error) {
	f, err := os.OpenFile(p.Address, os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	err = controlTTY(f, func(fd int) error {
		s, err := unix.IoctlGetTermios(fd, unix.TCGETS2)
		if err != nil {
			return err
		}
		s.Iflag = 0
		s.Oflag = 0
		s.Lflag = 0
		s.Cflag &^= unix.CBAUD | unix.CIBAUD | unix.CSIZE | unix.PARENB | unix.PARODD | unix.CMSPAR | unix.CSTOPB | unix.CRTSCTS
		s.Cflag |= unix.CLOCAL | unix.CREAD | unix.BOTHER
		s.Cflag |= map[string]uint32{"5": unix.CS5, "6": unix.CS6, "7": unix.CS7, "8": unix.CS8}[p.DataBits]
		if p.StopBits == "2" {
			s.Cflag |= unix.CSTOPB
		}
		if p.Parity != "n" {
			s.Cflag |= unix.PARENB
			if p.Parity == "o" {
				s.Cflag |= unix.PARODD
			}
		}
		switch p.Flow {
		case "h":
			s.Cflag |= unix.CRTSCTS
		case "x":
			s.Iflag |= unix.IXON | unix.IXOFF
		}
		s.Ispeed, s.Ospeed = uint32(p.Baud), uint32(p.Baud)
		s.Cc[unix.VMIN], s.Cc[unix.VTIME] = 1, 0
		return unix.IoctlSetTermios(fd, unix.TCSETS2, s)
	})
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("配置串口 %s：%w", p.Address, err)
	}
	return f, nil
}
