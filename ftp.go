package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/ftpclient"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

type ftpRemote struct {
	*ftpclient.Client
	release func()
}

func (f ftpRemote) Close() error { err := f.Client.Close(); f.release(); return err }
func openFTP(ctx context.Context, p Profile, test bool) (sftpclient.Remote, error) {
	p, err := loadCredentialProfile(p, !test)
	if err != nil {
		return nil, err
	}
	user, pass := p.User, p.trialPassword
	if pass == "" && p.Secret != "" {
		pass, err = keyring.Get(credentialsService, "password-"+p.Secret)
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return nil, err
		}
	}
	if user == "" {
		user = "anonymous"
	}
	if pass == "" {
		switch {
		case user == "anonymous":
			pass = "anonymous@"
		case test:
			return nil, errors.New(connectionText(ctx, "请填写FTP密码以测试连接"))
		default:
			pass, err = systemPrompt(ctx, "password", "SshSail · FTP", fmt.Sprintf(connectionText(ctx, "%s的密码"), user+"@"+p.Address))
			if err != nil {
				return nil, err
			}
		}
	}
	dial, release, err := hostDialer(ctx, p, test)
	if err != nil {
		return nil, err
	}
	c, err := ftpclient.Dial(ctx, net.JoinHostPort(p.Address, strconv.Itoa(p.Port)), user, pass, ftpclient.Dialer(dial))
	if err != nil {
		release()
		return nil, err
	}
	c.KeepAlive(time.Duration(p.KeepAlive) * time.Second)
	return ftpRemote{c, release}, nil
}
