package sshconn

import (
	"context"
	"errors"
	"fmt"
	"net"

	"golang.org/x/crypto/ssh/agent"
)

func (c *Conn) agentLink() (agent.ExtendedAgent, error) {
	root := c.transport()
	root.agentmu.Lock()
	defer root.agentmu.Unlock()
	if root.ctx.Err() != nil {
		return nil, ErrCanceled
	}
	if root.agentClient == nil {
		endpoint := agentAddress(root.config.AgentAddress)
		if endpoint == "" {
			return nil, errNoAgent
		}
		socket, err := dialAgent(endpoint)
		if err != nil {
			return nil, agentUnreachable(endpoint, err)
		}
		root.agentClient = agent.NewClient(socket)
		root.addCloser(root.agentSocketCloser(socket))
	}
	return root.agentClient, nil
}

// Closing the agent socket also releases a handshake blocked on an agent
// reply when the user cancels the connection.
func (c *Conn) agentSocketCloser(socket net.Conn) closerFunc {
	stop := context.AfterFunc(c.ctx, func() { _ = socket.Close() })
	return func() {
		if stop() {
			_ = socket.Close()
		}
	}
}

func (c *Conn) forwardAgent() error {
	transport := c.Client()
	if transport == nil {
		return errors.New("sshconn: no transport to forward the agent")
	}
	local, err := c.agentLink()
	if err != nil {
		return err
	}
	root := c.transport()
	root.agentmu.Lock()
	defer root.agentmu.Unlock()
	if root.agentForwardClient != transport {
		if err := agent.ForwardToAgent(transport, local); err != nil {
			return fmt.Errorf("ssh-agent forwarding: %w", err)
		}
		root.agentForwardClient = transport
	}
	return nil
}
func (s *Shell) AgentForwardNote() string {
	if err := s.agentForwardErr; err != nil {
		return err.Error()
	}
	return ""
}
