package sshconn

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const keepAliveRequest = "keepalive@openssh.com"

var (
	ErrKeepAliveUnsupported = errors.New("sshconn: transport uses TCP keepalive")
	ErrPingPending          = errors.New("sshconn: previous keepalive request is still unresolved")
	errNotConnected         = errors.New("sshconn: not connected")
)

func (cfg Config) validate() error {
	if cfg.DialTimeout < 0 {
		return errors.New("sshconn: dial timeout must not be negative")
	}
	if err := cfg.KeepAlive.validate(); err != nil {
		return err
	}
	for endpoint, setting := range cfg.EndpointKeepAlive {
		if err := setting.validate(); err != nil {
			return fmt.Errorf("%s: %w", endpoint.address(), err)
		}
	}
	return cfg.validateRelays()
}

func (setting KeepAliveConfig) validate() error {
	if setting.Interval < 0 || setting.Timeout < 0 {
		return errors.New("sshconn: keepalive intervals and timeouts must not be negative")
	}
	if setting.CountMax != nil {
		if *setting.CountMax < 0 || setting.Timeout != 0 {
			return errors.New("sshconn: keepalive count must be non-negative and cannot be combined with a timeout")
		}
	} else if (setting.Interval == 0) != (setting.Timeout == 0) {
		return errors.New("sshconn: keepalive needs an interval and a timeout")
	}
	return nil
}

func (cfg Config) validateRelays() error {
	if len(cfg.Relays) == 0 {
		return nil
	}
	throughHop := make(map[Endpoint]struct{}, len(cfg.ProxyJumps))
	if len(cfg.ProxyJumps) > 0 {
		for _, hop := range cfg.ProxyJumps[1:] {
			throughHop[hop.normalized()] = struct{}{}
		}
		target := Endpoint{Host: cfg.Host, Port: cfg.Port, User: cfg.User}
		throughHop[target.normalized()] = struct{}{}
	}
	for endpoint, relay := range cfg.Relays {
		if _, ok := throughHop[endpoint]; !ok {
			return fmt.Errorf("sshconn: relay for %s, which is not reached through a jump host", endpoint.address())
		}
		if err := CheckRelay(relay); err != nil {
			return fmt.Errorf("sshconn: relay for %s: %w", endpoint.address(), err)
		}
	}
	return nil
}

func (conn *Conn) dialThrough(client *ssh.Client, address string) (net.Conn, error) {
	if timeout := conn.config.DialTimeout; timeout > 0 {
		ctx, cancel := context.WithTimeout(conn.ctx, timeout)
		defer cancel()
		return client.DialContext(ctx, "tcp", address)
	}
	return client.DialContext(conn.ctx, "tcp", address)
}

func (conn *Conn) keepAliveFor(endpoint Endpoint) KeepAliveConfig {
	endpoint = endpoint.normalized()
	if setting, ok := conn.config.EndpointKeepAlive[endpoint]; ok {
		return setting
	}
	target := Endpoint{Host: conn.config.Host, Port: conn.config.Port, User: conn.config.User}
	if endpoint == target.normalized() {
		return conn.config.KeepAlive
	}
	return KeepAliveConfig{}
}

func (conn *Conn) usesTCPKeepAlive() bool {
	owner := conn.transport()
	owner.mu.Lock()
	defer owner.mu.Unlock()
	return owner.tcpKeepAlive
}

func configureTCPKeepAlive(socket net.Conn, setting KeepAliveConfig) bool {
	tcp, ok := socket.(interface {
		SetKeepAliveConfig(net.KeepAliveConfig) error
	})
	if !ok || setting.Interval <= 0 {
		return false
	}
	count := 1
	if setting.CountMax != nil {
		count = max(1, *setting.CountMax)
	}
	retry := setting.Timeout
	if retry == 0 {
		retry = setting.Interval
	}
	return tcp.SetKeepAliveConfig(net.KeepAliveConfig{
		Enable: true, Idle: setting.Interval, Interval: retry, Count: count,
	}) == nil
}

type aliveSocket struct {
	net.Conn
	received chan struct{}
}

func (socket *aliveSocket) Read(dst []byte) (int, error) {
	n, err := socket.Conn.Read(dst)
	if n != 0 {
		select {
		case socket.received <- struct{}{}:
		default: // The watcher only needs to know that traffic arrived.
		}
	}
	return n, err
}

type keepAliveWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (worker *keepAliveWorker) Close() error {
	worker.cancel()
	<-worker.done
	return nil
}

func (conn *Conn) monitor(run func(context.Context)) *keepAliveWorker {
	ctx, cancel := context.WithCancel(conn.ctx)
	worker := &keepAliveWorker{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(worker.done)
		run(ctx)
	}()
	return worker
}

// The transport answers global requests in order. All tabs and the automatic
// target watcher share one flight so a second probe never measures queue time.
type probeSlot struct {
	mu     sync.Mutex
	active *probeFlight
}

type probeFlight struct {
	done    chan struct{}
	started time.Time
	rtt     time.Duration
	err     error
}

func (slot *probeSlot) send(client *ssh.Client) (*probeFlight, bool) {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.active != nil {
		return slot.active, false
	}
	flight := &probeFlight{done: make(chan struct{}), started: time.Now()}
	slot.active = flight
	go func() {
		// Both SSH success and SSH failure messages prove that the peer replied.
		_, _, flight.err = client.SendRequest(keepAliveRequest, true, nil)
		flight.rtt = time.Since(flight.started)
		slot.mu.Lock()
		slot.active = nil
		close(flight.done)
		slot.mu.Unlock()
	}()
	return flight, true
}

func (conn *Conn) startKeepAlive(client *ssh.Client) *keepAliveWorker {
	target := Endpoint{Host: conn.config.Host, Port: conn.config.Port, User: conn.config.User}
	setting := conn.keepAliveFor(target)
	if setting.Interval <= 0 || setting.CountMax != nil || conn.usesTCPKeepAlive() {
		return nil
	}
	return conn.monitor(func(ctx context.Context) {
		tick := time.NewTicker(setting.Interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			if ctx.Err() != nil {
				return
			}
			flight, fresh := conn.ping.send(client)
			if !fresh && time.Since(flight.started) < setting.Timeout {
				continue
			}
			remaining := setting.Timeout - time.Since(flight.started)
			if err := awaitProbe(ctx, flight, remaining); err != nil {
				if ctx.Err() == nil {
					conn.disconnectFor(client, err)
				}
				return
			}
		}
	})
}

func awaitProbe(ctx context.Context, flight *probeFlight, timeout time.Duration) error {
	select {
	case <-flight.done:
		return flight.err
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-flight.done:
		return flight.err
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ErrKeepAliveTimeout
	}
}

func (conn *Conn) startCountKeepAlive(client *ssh.Client, socket *aliveSocket, setting KeepAliveConfig, target bool) {
	slot := &probeSlot{}
	if target {
		slot = &conn.ping
	}
	limit := *setting.CountMax
	worker := conn.monitor(func(ctx context.Context) {
		timer := time.NewTimer(setting.Interval)
		defer timer.Stop()
		consecutive := 0
		var flight *probeFlight
		var reply <-chan struct{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-socket.received:
				consecutive = 0
				timer.Reset(setting.Interval)
			case <-reply:
				if flight.err != nil {
					conn.disconnectFor(client, flight.err)
					return
				}
				consecutive, reply = 0, nil
				timer.Reset(setting.Interval)
			case <-timer.C:
				if ctx.Err() != nil {
					return
				}
				consecutive++
				if consecutive > limit {
					conn.disconnectFor(client, ErrKeepAliveTimeout)
					return
				}
				if reply == nil {
					flight, _ = slot.send(client)
					reply = flight.done
				}
				timer.Reset(setting.Interval)
			}
		}
	})
	conn.addCloser(worker)
}

func (conn *Conn) disconnectFor(client *ssh.Client, cause error) {
	if conn.recordDisconnect(fmt.Errorf("%w: %w", ErrDisconnected, cause)) {
		_ = client.Close()
	}
}

func (conn *Conn) recordDisconnect(err error) bool {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.disconnectErr == nil && conn.ctx.Err() == nil {
		conn.disconnectErr = err
		return true
	}
	return false
}

func (conn *Conn) closedError(waitErr error) error {
	conn.mu.Lock()
	announced := conn.disconnectErr
	conn.mu.Unlock()
	if announced != nil {
		return announced
	}
	if conn.ctx.Err() != nil {
		return nil
	}
	if waitErr == nil {
		return ErrDisconnected
	}
	return fmt.Errorf("%w: %w", ErrDisconnected, waitErr)
}

func (conn *Conn) probeClient() (*ssh.Client, error) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.client == nil || conn.status.Phase != PhaseConnected {
		return nil, errNotConnected
	}
	return conn.client, nil
}

func (conn *Conn) probe(ctx context.Context, client *ssh.Client, defaultTimeout time.Duration) (time.Duration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, set := ctx.Deadline(); !set {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	flight, fresh := conn.transport().ping.send(client)
	if !fresh {
		return 0, ErrPingPending
	}
	select {
	case <-flight.done:
		return flight.rtt, flight.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// Verify checks the transport after a network change, including in a
// remaining tab after the original tab has been closed.
func (conn *Conn) Verify(ctx context.Context) error {
	client, err := conn.probeClient()
	if err != nil || conn.usesTCPKeepAlive() {
		return err
	}
	_, err = conn.probe(ctx, client, 3*time.Second)
	if err != nil && !errors.Is(err, ErrPingPending) && !errors.Is(err, context.Canceled) {
		conn.transport().disconnectFor(client, fmt.Errorf("link changed: %w", err))
	}
	return err
}

// Ping leaves an unanswered probe in flight when its caller times out. A
// later call can measure RTT as soon as the transport answers or closes.
func (conn *Conn) Ping(ctx context.Context) (time.Duration, error) {
	client, err := conn.probeClient()
	if err != nil {
		return 0, err
	}
	if conn.usesTCPKeepAlive() {
		return 0, ErrKeepAliveUnsupported
	}
	return conn.probe(ctx, client, 2*time.Second)
}
