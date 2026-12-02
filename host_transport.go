package main

import (
	"context"
	"net"
	"time"

	ds "github.com/zatxm/sshsail/internal/desktop"
)

func hostDialer(ctx context.Context, p Profile, test bool) (ds.Dialer, func(), error) {
	direct := &net.Dialer{Timeout: 12 * time.Second}
	if p.JumpHost == "" && p.Jump == "" {
		if proxy := p.proxy(); proxy != nil {
			return func(c context.Context, _, addr string) (net.Conn, error) { return proxy.Dial(c, 12*time.Second, addr) }, func() {}, nil
		}
		return direct.DialContext, func() {}, nil
	}
	route, err := hostRoute(p)
	if err != nil {
		return nil, nil, err
	}
	hop := route[len(route)-1]
	if p.ProxyType != "" {
		hop.ProxyType = p.ProxyType
		hop.ProxyAddress = p.ProxyAddress
	}
	conn, _, err := nativeSSHConnect(ctx, hop, false, test)
	if err != nil {
		return nil, nil, err
	}
	return conn.DialContext, conn.Close, nil
}
