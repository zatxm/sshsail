package main

import (
	"context"
	"os/exec"
)

func backgroundSSH(ctx context.Context, args ...string) *exec.Cmd {
	return backgroundCommand(ctx, "ssh", args...)
}

func connectionArgs(_ context.Context, p Profile) ([]string, error) { return p.sshArgs(), p.validate() }
func ptyCommand(ctx context.Context, p *Profile) ([]string, error) {
	if login, _ := ctx.Value(cliLaunchKey{}).(*cliLaunch); p == nil && login != nil {
		return login.Args, nil
	}
	if p == nil {
		return []string{shell()}, nil
	}
	if p.Protocol == "SSH" {
		args, err := connectionArgs(ctx, *p)
		if err != nil {
			return nil, err
		}
		return append(append([]string{"ssh"}, args...), "--", p.Address), nil
	}
	return p.command()
}
