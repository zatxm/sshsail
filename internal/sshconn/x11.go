package sshconn

import (
	"errors"

	"github.com/zatxm/sshsail/internal/x11fwd"
	"golang.org/x/crypto/ssh"
)

var (
	ErrX11Refused = errors.New("the server refused X11 forwarding")
	errX11Handler = errors.New("x11 channels are already handled")
)

func (conn *Conn) requestX11(client *ssh.Client, session *ssh.Session, env x11fwd.Environ) (*x11fwd.Grant, error) {
	hub, err := conn.transport().displayChannels(client)
	if err != nil {
		return nil, err
	}
	access, err := hub.Register(env)
	if err != nil {
		return nil, err
	}

	// RFC 4254 §6.3.1. The real display cookie stays within the hub.
	request := ssh.Marshal(struct {
		Single   bool
		Protocol string
		Cookie   string
		Screen   uint32
	}{false, access.Protocol(), access.Cookie(), access.Screen()})
	accepted, err := session.SendRequest("x11-req", true, request)
	if accepted && err == nil {
		return access, nil
	}
	access.Release()
	if err != nil {
		return nil, err
	}
	return nil, ErrX11Refused
}

func (owner *Conn) displayChannels(client *ssh.Client) (*x11fwd.Hub, error) {
	owner.x11mu.Lock()
	defer owner.x11mu.Unlock()

	if owner.x11client == client {
		return owner.x11, nil
	}
	incoming := client.HandleChannelOpen("x11")
	if incoming == nil {
		return nil, errX11Handler
	}
	hub := x11fwd.NewHub()
	owner.x11client, owner.x11 = client, hub
	go hub.Serve(incoming)
	return hub, nil
}

func (shell *Shell) X11Err() error { return shell.x11Err }
