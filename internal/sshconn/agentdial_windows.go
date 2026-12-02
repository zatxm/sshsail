package sshconn

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
)

func dialAgentPipe(address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), agentDialTimeout)
	defer cancel()
	return winio.DialPipeContext(ctx, address)
}
