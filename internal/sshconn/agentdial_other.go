//go:build !windows

package sshconn

import (
	"errors"
	"net"
)

func dialAgentPipe(_ string) (net.Conn, error) {
	return nil, errors.New("ssh-agent named pipes require Windows")
}
