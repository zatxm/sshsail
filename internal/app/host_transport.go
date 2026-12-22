package app

import (
	"context"
	"net"
	"time"

	ds "github.com/zatxm/sshsail/internal/desktop"
)

func hostDialer(ctx context.Context, p Profile, test bool) (ds.Dialer, func(), error) {
	direct := &net.Dialer{Timeout: 12 * time.Second}
	if !p.hasSSHRoute() {
		proxy, err := p.proxy()
		if err != nil {
			return nil, nil, err
		}
		if proxy != nil {
			return func(c context.Context, _, addr string) (net.Conn, error) { return proxy.Dial(c, 12*time.Second, addr) }, func() {}, nil
		}
		return direct.DialContext, func() {}, nil
	}
	route, err := hostRoute(p)
	if err != nil {
		return nil, nil, err
	}
	hop := route[len(route)-1]
	hop.UseProxy, hop.syncProxyURL, hop.preferDirect = p.UseProxy, p.syncProxyURL, p.preferDirect
	conn, _, err := nativeSSHConnect(ctx, hop, false, test)
	if err != nil {
		return nil, nil, err
	}
	return conn.DialContext, conn.Close, nil
}
