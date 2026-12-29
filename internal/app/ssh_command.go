package app

import (
	"context"
	"errors"
	"os/exec"
)

func backgroundSSH(ctx context.Context, args ...string) *exec.Cmd {
	return backgroundCommand(ctx, "ssh", args...)
}

func connectionArgs(p Profile, batch bool) (args []string, dir string, err error) {
	if p.Tunnel.Address != "" {
		return nil, "", errors.New("自定义SSH通道需要使用应用内SSH认证")
	}
	if err := p.validate(); err != nil {
		return nil, "", err
	}
	dir, config, err := p.openSSHTrustConfig(batch)
	if err != nil {
		return nil, "", err
	}
	return append([]string{"-F", config}, p.sshArgs()...), dir, nil
}
func ptyCommand(ctx context.Context, p *Profile) (args []string, dir string, err error) {
	if login, _ := ctx.Value(cliLaunchKey{}).(*cliLaunch); p == nil && login != nil {
		return login.Args, login.Dir, nil
	}
	if p == nil {
		program, err := shell()
		return []string{program}, "", err
	}
	if p.Protocol == "ADB" {
		program, err := adbProgram()
		if err != nil {
			return nil, "", err
		}
		return []string{program, "-s", p.Address, "shell", "-tt"}, "", nil
	}
	if p.Protocol == "SSH" {
		args, dir, err := connectionArgs(*p, false)
		if err != nil {
			return nil, "", err
		}
		return append(append([]string{"ssh"}, args...), "--", p.Address), dir, nil
	}
	args, err = p.command()
	return args, "", err
}
