// Package sshconn dials an SSH server, optionally through SSH jump hosts, and
// walks every endpoint through host-key verification and authentication.
// The connection runs on its own goroutine; the UI reads Status snapshots and
// answers prompts through methods, so the window thread never blocks on the
// network.
package sshconn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/zatxm/sshsail/internal/x11fwd"
)

// Phase is where a connection is in its life.
type Phase uint8

const (
	// PhaseConnecting covers the TCP dial and the key exchange.
	PhaseConnecting Phase = iota
	// PhaseHostKeyPrompt waits for the user to accept or reject a new or
	// changed host key.
	PhaseHostKeyPrompt
	// PhaseAuthenticating covers key and agent attempts, no input needed.
	PhaseAuthenticating
	// PhaseKeyPassphrasePrompt waits for an encrypted private-key passphrase.
	PhaseKeyPassphrasePrompt
	// PhasePasswordPrompt waits for the account password.
	PhasePasswordPrompt
	// PhaseConnected means the server accepted the credentials.
	PhaseConnected
	// PhaseFailed is terminal; Status.Err says why.
	PhaseFailed
	// PhaseClosed is terminal after a connected session ended or was closed.
	PhaseClosed
)

// Errors a connection can end with. Test with errors.Is.
var (
	ErrCanceled         = errors.New("sshconn: canceled")
	ErrHostKeyRejected  = errors.New("sshconn: host key rejected")
	ErrHostKeyChanged   = errors.New("sshconn: host key changed")
	ErrAuthFailed       = errors.New("sshconn: authentication failed")
	ErrDisconnected     = errors.New("sshconn: disconnected")
	ErrKeepAliveTimeout = errors.New("sshconn: keepalive timed out")
	// ErrTooManyAuthAttempts is the authentication failure of a server that
	// ended the connection because the client offered too many keys. It is also
	// ErrAuthFailed, so callers that only distinguish refused credentials keep
	// working; a caller that can name the setting which avoids it tests this
	// error first.
	ErrTooManyAuthAttempts = errors.New("sshconn: too many authentication attempts")
)

// HostKeyInfo describes the key a server presented.
type HostKeyInfo struct {
	// Address is the host:port the key was presented for.
	Address string
	// Type is the key algorithm, such as ssh-ed25519.
	Type string
	// Fingerprint is the SHA256 fingerprint in the form OpenSSH prints.
	Fingerprint string
	// Changed says the address has a trusted key of this type and the server
	// presented a different one.
	Changed bool
	// Known lists the fingerprints on file for this address whose key type
	// matches the presented key when Changed is set; it is empty for a first
	// connection.
	Known []string
	// File is the known-hosts file that holds (or will hold) the entry.
	File string
}

// Endpoint identifies one SSH account.
type Endpoint struct {
	Host string
	Port uint16
	User string
}

// Authentication describes which credentials one endpoint may use.
type Authentication struct {
	// Methods limits the SSH authentication methods offered. Zero uses the
	// default methods. Kerberos is opt-in.
	Methods AuthMethods
	// RequirePublicKey permits other methods only after the server reports
	// partial success for publickey. A rejected or unavailable key cannot fall
	// back to a password or keyboard-interactive login.
	RequirePublicKey bool
	// IdentityFiles lists private keys to try. Nil means the default OpenSSH
	// identities; an empty slice disables identity files.
	IdentityFiles []string
	// AdditionalIdentityFiles are tried after IdentityFiles, or after the
	// default identities when IdentityFiles is nil.
	AdditionalIdentityFiles []string
	// Agent controls whether the running ssh-agent is offered.
	Agent          bool
	IdentitiesOnly bool
}

// Equal reports whether two endpoints would authenticate the same way: the
// methods, identities and agent they offer. A connection authenticated under
// one policy is not another endpoint's connection, so it must not stand in for
// a login that endpoint is configured to make (and that the server may refuse).
// Nil and empty identity lists differ: nil tries the default identities, empty
// tries none.
func (a Authentication) Equal(b Authentication) bool {
	if a.Methods != b.Methods || a.RequirePublicKey != b.RequirePublicKey ||
		a.Agent != b.Agent || a.IdentitiesOnly != b.IdentitiesOnly {
		return false
	}
	return sameIdentityList(a.IdentityFiles, b.IdentityFiles) &&
		sameIdentityList(a.AdditionalIdentityFiles, b.AdditionalIdentityFiles)
}

func sameIdentityList(a, b []string) bool {
	return (a == nil) == (b == nil) && slices.Equal(a, b)
}

// SecurityKeyRequest names one hardware security-key identity the connection
// has to use. Path is a file path, or a StoredKeyPrefix reference.
type SecurityKeyRequest struct {
	Path      string
	PublicKey ssh.PublicKey
}

// StoredKeyPrefix starts the name of a private key that is not a file but is
// kept by the application, which Config.StoredKey reads. An absolute path never
// starts with it.
const StoredKeyPrefix = "sshkey:"

// IsStoredKey reports whether an entry of an identity list names a key kept by
// the application and not a file.
func IsStoredKey(ref string) bool { return strings.HasPrefix(ref, StoredKeyPrefix) }

// AuthMethods is a bit set of SSH authentication methods.
type AuthMethods uint8

const (
	AuthPublicKey AuthMethods = 1 << iota
	AuthKeyboardInteractive
	AuthPassword
	AuthKerberos
	AuthAll = AuthPublicKey | AuthKeyboardInteractive | AuthPassword
)

// EndpointRole says which endpoint currently owns the connection status.
type EndpointRole uint8

const (
	EndpointTarget EndpointRole = iota
	EndpointProxyJump
)

// Question is one prompt a server asks during keyboard-interactive
// authentication. The plain password method is one secret question without
// wording.
type Question struct {
	// Text is the server's own wording.
	Text string
	// Secret marks an answer that must not be shown as it is typed.
	Secret bool
}

// Status is a consistent snapshot of a connection.
type Status struct {
	// Version increases with every change, so a reader can tell cheaply
	// whether anything happened since it last looked.
	Version uint64
	// ConnectionGeneration identifies this authenticated transport for its
	// lifetime. Shared tabs keep the value of the connection they borrow.
	ConnectionGeneration uint64
	Phase                Phase
	// Endpoint is the account currently being connected or authenticated.
	Endpoint Endpoint
	// EndpointRole distinguishes the final target from its jump hosts.
	EndpointRole EndpointRole
	// Attempt counts password prompts, starting at 1. Above 1 the previous
	// password was refused.
	Attempt int
	// Questions are the prompts the server is waiting for, in order. The
	// plain password method is one secret question with no wording.
	Questions []Question
	// IdentityPath is the encrypted private key awaiting a passphrase.
	IdentityPath string
	HostKey      HostKeyInfo
	Banner       string
	// ServerVersion is the server's identification string once known.
	ServerVersion string
	// Method names how the user authenticated, once connected.
	Method string
	// SecurityKey is set while an ssh-agent is waiting for the user to touch
	// or approve a hardware security key.
	SecurityKey bool
	// System is detected after authentication without writing to the user's
	// interactive shell. It remains unknown when command sessions are refused.
	System RemoteSystem
	// SystemProvisional marks System as the identification string's guess
	// rather than the host's own answer. A derivative shares its parent's
	// OpenSSH, so the guess may name the distribution the host was built from
	// instead of the one it is: it fills a blank, and never more than that.
	SystemProvisional bool
	// ProbeRefused reports that the server ended an established connection on
	// the client's own optional command probes: the pty and shell it permits
	// were evidently not the whole of what it accepts. The owner should retry
	// with Config.InteractiveOnly, which is what such a server requires.
	ProbeRefused bool
	// Negotiated is what the last endpoint agreed on, once its handshake is done.
	Negotiated Negotiated
	// Skipped names identity files not offered to the server: those the user
	// chose not to unlock, and unusable ones, which carry the reason.
	Skipped []string
	// Err describes a failed connection attempt or an unexpected end to an
	// established connection. It is nil when Close or Cancel ended the session.
	Err error
}

var nextConnectionGeneration atomic.Uint64

// KeepAliveConfig probes an established SSH connection for liveness. A zero
// value is disabled and starts no timer or goroutine.
type KeepAliveConfig struct {
	// Interval is the idle time between probes. A positive value enables
	// keepalive; zero disables it.
	Interval time.Duration
	// Timeout bounds each probe response. It must be positive when Interval is.
	Timeout  time.Duration
	CountMax *int
	// UseTCP avoids SSH global requests on gateways that accept interactive
	// traffic only. Non-TCP streams retain the request-based probe as a fallback.
	UseTCP bool
}

// Config describes one connection attempt.
type Config struct {
	Host string
	Port uint16
	User string
	// ProxyJumps routes the target connection through independently verified and
	// authenticated SSH endpoints, ordered outermost to innermost. An empty slice
	// connects directly.
	ProxyJumps []Endpoint
	// KnownHostsPath is the app-owned file that remembers trusted keys. It is
	// created on first use.
	KnownHostsPath string
	// TrustedFiles are additional read-only OpenSSH host-key databases.
	TrustedFiles []string
	// InspectHostKey returns the target's key before user authentication.
	InspectHostKey bool
	// IdentityFiles lists private keys to try. Nil means ~/.ssh/id_ed25519,
	// id_ecdsa, and id_rsa when they exist; an empty slice disables defaults.
	IdentityFiles []string
	// AdditionalIdentityFiles are tried after IdentityFiles (or the default
	// identities when IdentityFiles is nil).
	AdditionalIdentityFiles []string
	// StoredKey reads the private key the application keeps for itself, named in
	// the identity lists by a StoredKeyPrefix reference instead of a file path.
	// It is called from the connection's goroutine, only after the host key is
	// accepted. Nil means the application keeps none, and such a reference is
	// skipped.
	StoredKey func(ref string) ([]byte, error)
	// StoredCertificate reads the OpenSSH user certificate the application keeps
	// with the stored key ref. Nil, an empty slice, or a nil error with no
	// certificate means the key has none, and it is offered on its own. Like
	// StoredKey it is called only after the host key is accepted.
	StoredCertificate func(ref string) ([]byte, error)
	// Agent controls whether the running ssh-agent is offered. It is ignored
	// when there is no agent to offer (see AgentAddress).
	Agent bool
	// AgentAddress is where the ssh-agent listens: a Unix socket path, or on
	// Windows a named pipe such as \\.\pipe\openssh-ssh-agent. Empty uses
	// SSH_AUTH_SOCK, and on Windows the OpenSSH pipe when that is unset.
	AgentAddress string
	// SecurityKeyAgent prepares an agent for a hardware security key (an
	// OpenSSH sk-* identity). It is called only after the host key is accepted,
	// once for each security-key identity. The returned release is called when
	// the connection closes; nil means nothing to release. Nil disables the
	// preparation, and such a key then uses the default agent or is reported
	// as skipped.
	SecurityKeyAgent func(SecurityKeyRequest) (address string, release func(), err error)
	// Authentication overrides the legacy identity, agent and password policy
	// for individual endpoints. An endpoint not in the map uses the fields
	// above and every supported authentication method.
	Authentication map[Endpoint]Authentication
	// Relays names the endpoints whose connection leaves the hop before them
	// through a relay program run in that hop's shell, instead of a direct-tcpip
	// channel: for a jump host that only offers a shell. The key is the endpoint
	// reached, so only the target and every jump host but the first can have one.
	Relays map[Endpoint]Relay
	// Proxy, when set and not bypassed for the destination, carries the first
	// TCP connection: to the target, or to the first jump host.
	Proxy *Proxy
	// DialTimeout bounds each TCP connect, including connects made through jump
	// hosts. Zero disables the timeout.
	DialTimeout time.Duration
	// KeepAlive optionally detects an unresponsive established connection.
	KeepAlive         KeepAliveConfig
	EndpointKeepAlive map[Endpoint]KeepAliveConfig
	// InteractiveOnly keeps the connection to the interactive session alone:
	// the client asks for the pty and the shell, and for nothing else. A
	// gateway that permits only an interactive login ends the whole connection
	// on a command session, a shell integration probe or a locale request, so
	// none of those may be sent to one. The cost is that the host's system and
	// default shell stay unknown, and that directories cannot be followed.
	InteractiveOnly bool
	// PrimaryShell says this connection will carry an interactive shell, so the
	// optional command sessions must not open before it. sshd sends the
	// connection's login message (PAM's MOTD, pam_lastlog) to the first session
	// channel and drops it for a command session: a probe that opens first
	// consumes the user's login banner. With PrimaryShell the probes wait for
	// OpenShell to accept its shell request (see ADR 0025).
	PrimaryShell bool
	// NoProbes keeps optional command sessions off this connection entirely.
	// It is for a connection that carries one service of its own — a file
	// transport, say — where a server may allow only that channel and where a
	// probe could take its place.
	NoProbes bool
	// Algorithms sets what each endpoint negotiates, keyed by "host:port" as
	// Endpoint formats it. An endpoint without an entry keeps the defaults.
	Algorithms map[string]Algorithms
	// Notify is called from the connection goroutine after every change of
	// Status. It must be safe to call from any goroutine and must not block.
	Notify func()
}

// Conn is one SSH connection. Methods are safe for concurrent use.
type Conn struct {
	config Config
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu         sync.Mutex
	status     Status
	prompt     authMailbox
	client     *ssh.Client
	closers    []io.Closer
	lastMethod string // owned by the handshake goroutine
	// closersClosed is set by closeAuxiliary under mu: a closer registered
	// afterwards is closed at once instead of waiting for a drain that already
	// happened.
	closersClosed bool
	// disconnectErr records why an established connection was force-closed.
	disconnectErr error
	// tcpKeepAlive reports that the target transport is probed by the operating
	// system's TCP keepalive instead of keepalive@openssh.com requests. It is
	// written by the target handshake and read by the keepalive worker and the
	// probe methods, always under mu.
	tcpKeepAlive bool

	// x11 serves the X11 channels of the current client for every tab on it.
	x11mu     sync.Mutex
	x11client *ssh.Client
	x11       *x11fwd.Hub

	// agentClient is the local ssh-agent, dialed once for authentication and
	// agent forwarding alike; agentForwardClient is the client whose
	// "auth-agent@openssh.com" channels are already being served from it.
	agentmu            sync.Mutex
	agentClient        agent.ExtendedAgent
	agentForwardClient *ssh.Client

	// A connection can carry several tabs (see Share). The Conn that dialed is
	// the owner: it holds the client and the goroutine, and lives on, retired,
	// while shares remain after its own tab has closed. A shared Conn has the
	// owner it borrows from and no goroutine.
	owner         *Conn
	shares        []*Conn
	retired       bool
	terminated    bool
	listenPending chan struct{}
	doneOnce      sync.Once
	ping          probeSlot

	// probes tracks the optional command sessions opened beside the user's
	// shell. It is shared by every tab on this transport, because the server's
	// answer to one is about the connection, not the tab.
	probes *auxiliaryProbes

	// primary is closed once the interactive shell this connection is for has
	// been accepted, or the connection ends without one. The optional probes
	// wait on it so the login message reaches the shell, not a command session
	// that sshd prints nothing for.
	primary     chan struct{}
	primaryOnce sync.Once
}

// finish closes the done channel once, whichever of the goroutine ending and
// the tab letting go comes first.
func (conn *Conn) finish() { conn.doneOnce.Do(func() { close(conn.done) }) }

// Each hop runs its authentication callbacks in order. A single mailbox
// handles the whole route and never retains a submitted credential after use.
type authMailbox struct {
	wake   chan struct{}
	phase  Phase
	result reply
}

type reply struct {
	accept bool
	save   bool
	// answers are the replies to Questions, in order; a key passphrase is one.
	answers []string
}

// Dial starts connecting in the background and returns at once.
func Dial(config Config) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	conn := &Conn{
		config: config, ctx: ctx, cancel: cancel, done: make(chan struct{}),
		status: Status{ConnectionGeneration: nextConnectionGeneration.Add(1)},
		probes: newAuxiliaryProbes(),
	}
	if config.PrimaryShell {
		conn.primary = make(chan struct{})
	}
	go conn.run()
	return conn
}

// releasePrimaryShell lets the optional command sessions run. The interactive
// shell has been accepted (or can no longer come), so the connection's login
// message has already reached the session that was going to display it.
func (conn *Conn) releasePrimaryShell() {
	conn = conn.transport()
	if conn.primary == nil {
		return
	}
	conn.primaryOnce.Do(func() { close(conn.primary) })
}

// transport is the Conn that dialed the SSH connection: a tab sharing it has
// no gate of its own, because the login message is the transport's.
func (conn *Conn) transport() *Conn {
	if conn.owner != nil {
		return conn.owner
	}
	return conn
}

// waitPrimaryShell blocks until the shell this connection is for has been
// accepted. A connection that never asked for one is not delayed.
func (conn *Conn) waitPrimaryShell() {
	conn = conn.transport()
	if conn.primary == nil {
		return
	}
	select {
	case <-conn.primary:
	case <-conn.ctx.Done():
	}
}

// SessionClient returns the authenticated client for a session that is not the
// connection's interactive shell: a command, a file transfer, a monitor. Such a
// session waits until the shell has been accepted, because sshd gives the
// connection's login message to the first session that starts a program and
// drops it for anything but a shell (ADR 0025). It returns early, with the
// error that ended the wait, when ctx or the connection is done.
func (conn *Conn) SessionClient(ctx context.Context) (*ssh.Client, error) {
	root := conn.transport()
	if root.primary != nil {
		select {
		case <-root.primary:
		case <-ctx.Done():
		case <-conn.ctx.Done():
		case <-root.ctx.Done():
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if conn.ctx.Err() != nil || root.ctx.Err() != nil {
		return nil, ErrCanceled
	}
	client := conn.Client()
	if client == nil {
		return nil, errNotConnected
	}
	return client, nil
}

// Status returns the current snapshot.
func (conn *Conn) Status() Status {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.status
}

// Done is closed once the connection goroutine has finished, which is when the
// connection failed, was closed, or its session ended.
func (conn *Conn) Done() <-chan struct{} { return conn.done }

// Client returns the authenticated SSH client, or nil before PhaseConnected.
func (conn *Conn) Client() *ssh.Client {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return conn.client
}

// DialContext opens one stream through the authenticated SSH connection. It
// fails before PhaseConnected and observes ctx while the channel is opening.
func (conn *Conn) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	client := conn.Client()
	if client == nil {
		return nil, errNotConnected
	}
	return client.DialContext(ctx, network, address)
}

// IsChannelRefused reports whether err is the server declining to open an SSH
// channel, which is how a server that disallows forwarding answers a forwarded
// connection: administratively prohibited.
func IsChannelRefused(err error) bool {
	reason, ok := errors.AsType[*ssh.OpenChannelError](err)
	return ok && reason.Reason == ssh.Prohibited
}

// Listen asks the authenticated SSH server to open one remote listener.
func (conn *Conn) Listen(network, address string) (net.Listener, error) {
	return conn.ListenContext(context.Background(), network, address, nil)
}

// TrustHostKey answers a host-key prompt by accepting the key. With save the
// key is remembered; without it the key is trusted for this connection only.
func (conn *Conn) TrustHostKey(save bool) {
	conn.answer(PhaseHostKeyPrompt, reply{accept: true, save: save})
}

// RejectHostKey answers a host-key prompt by refusing the key.
func (conn *Conn) RejectHostKey() {
	conn.answer(PhaseHostKeyPrompt, reply{})
}

// SubmitAnswers answers the open keyboard-interactive or password prompt with
// one answer per question, in the order the server asked them.
func (conn *Conn) SubmitAnswers(answers []string) {
	conn.answer(PhasePasswordPrompt, reply{accept: true, answers: slices.Clone(answers)})
}

// SubmitPassword answers a password prompt, which is one question.
func (conn *Conn) SubmitPassword(password string) {
	conn.answer(PhasePasswordPrompt, reply{accept: true, answers: []string{password}})
}

// SubmitKeyPassphrase answers an encrypted private-key prompt.
func (conn *Conn) SubmitKeyPassphrase(passphrase string) {
	conn.answer(PhaseKeyPassphrasePrompt, reply{accept: true, answers: []string{passphrase}})
}

// SkipIdentity declines the encrypted private key currently awaiting a
// passphrase and continues with the remaining authentication methods.
func (conn *Conn) SkipIdentity() {
	conn.answer(PhaseKeyPassphrasePrompt, reply{})
}

// Cancel starts ending the connection and answers any open prompt as
// canceled. It returns at once, so the UI thread can call it; Done reports when
// the goroutine has finished. A connection that other tabs share is not ended
// for them: this tab lets go of it, and the last to do so ends it.
func (conn *Conn) Cancel() { conn.releaseTab() }

// Close is Cancel that also waits for the connection goroutine, so it must not
// be called from Notify.
func (conn *Conn) Close() {
	conn.Cancel()
	<-conn.done
}

// Answering a dismissed prompt or sending a second answer is a no-op.
func (conn *Conn) answer(phase Phase, response reply) {
	conn.mu.Lock()
	if inbox := &conn.prompt; inbox.phase == phase && inbox.wake != nil {
		inbox.phase = PhaseConnecting
		inbox.result = response
		inbox.wake <- struct{}{}
	}
	conn.mu.Unlock()
}

func (conn *Conn) ask(phase Phase, fill func(*Status)) (reply, error) {
	if conn.ctx.Err() != nil {
		return reply{}, ErrCanceled
	}
	conn.mu.Lock()
	inbox := &conn.prompt
	if inbox.wake == nil {
		inbox.wake = make(chan struct{}, 1)
	}
	wake := inbox.wake
	inbox.phase = phase
	conn.status.Phase = phase
	conn.status.Questions = nil
	if fill != nil {
		fill(&conn.status)
	}
	conn.status.Version++
	conn.mu.Unlock()
	conn.notify()

	select {
	case <-wake:
	case <-conn.ctx.Done():
	}
	conn.mu.Lock()
	result := inbox.result
	inbox.phase, inbox.result = PhaseConnecting, reply{}
	conn.mu.Unlock()
	if conn.ctx.Err() != nil {
		clear(result.answers)
		return reply{}, ErrCanceled
	}
	return result, nil
}

// update mutates the status under the lock and tells the UI.
func (conn *Conn) update(change func(*Status)) {
	conn.mu.Lock()
	change(&conn.status)
	conn.status.Version++
	conn.mu.Unlock()
	conn.notify()
}

func (conn *Conn) notify() {
	if conn.config.Notify != nil {
		conn.config.Notify()
	}
}

func (endpoint Endpoint) normalized() Endpoint {
	if endpoint.Port != 0 {
		return endpoint
	}
	endpoint.Port = 22
	return endpoint
}

// EndpointKey is how Config.Algorithms names an endpoint.
func EndpointKey(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}

func (endpoint Endpoint) address() string {
	return EndpointKey(endpoint.Host, endpoint.Port)
}

func (conn *Conn) run() {
	defer conn.finish()
	defer conn.closeAuxiliary()
	defer conn.cancel()
	defer conn.releasePrimaryShell()

	client, peer, err := conn.openRoute()
	if err != nil {
		conn.update(func(s *Status) {
			conn.prompt = authMailbox{}
			s.Questions, s.IdentityPath = nil, ""
			s.Phase, s.Err = PhaseFailed, err
			if conn.ctx.Err() != nil && !errors.Is(err, ErrHostKeyChanged) {
				s.Err = ErrCanceled
				if conn.disconnectErr != nil {
					s.Err = conn.disconnectErr
				}
			}
		})
		return
	}

	stop := context.AfterFunc(conn.ctx, func() { _ = client.Close() })
	guess := classifyBanner(peer)
	probe := !conn.config.InteractiveOnly && !conn.config.NoProbes &&
		standardImplementation(peer) && (guess == SystemUnknown || guess == SystemUbuntu || guess == SystemDebian)
	conn.update(func(s *Status) {
		conn.client = client
		conn.prompt = authMailbox{}
		s.Phase, s.ServerVersion, s.Method = PhaseConnected, peer, conn.lastMethod
		s.Questions, s.IdentityPath = nil, ""
		if !probe {
			s.System = guess
		}
	})

	if probe {
		go conn.detectSystem(client, peer)
	}
	keepAlive := conn.startKeepAlive(client)
	err = client.Wait()
	stop()
	if keepAlive != nil {
		_ = keepAlive.Close()
	}
	cause := conn.closedError(err)
	refused := cause != nil && conn.probeState().settle(auxiliaryProbeSettle)
	conn.update(func(s *Status) {
		conn.client = nil
		s.Phase, s.Err, s.ProbeRefused = PhaseClosed, cause, refused
	})
	conn.endShares(cause)
}

func (conn *Conn) openRoute() (*ssh.Client, string, error) {
	if err := conn.config.validate(); err != nil {
		return nil, "", err
	}
	target := (Endpoint{Host: conn.config.Host, Port: conn.config.Port, User: conn.config.User}).normalized()
	if target.Host == "" {
		return nil, "", errors.New("sshconn: no host")
	}
	trust, err := newHostKeys(conn.config.KnownHostsPath, conn.config.TrustedFiles...)
	if err != nil {
		return nil, "", err
	}
	var parent *ssh.Client
	var hop Endpoint
	finish := len(conn.config.ProxyJumps)
	for i := 0; ; i++ {
		endpoint, role := target, EndpointTarget
		if i < finish {
			endpoint, role = conn.config.ProxyJumps[i].normalized(), EndpointProxyJump
			if endpoint.Host == "" {
				return nil, "", fmt.Errorf("proxy jump %d: no host", i+1)
			}
		}
		conn.beginEndpoint(endpoint, role)
		wire, err := conn.openEndpoint(parent, hop, endpoint)
		var client *ssh.Client
		var banner string
		if err == nil {
			client, banner, err = conn.handshake(endpoint, role, wire, trust)
		}
		if i == finish {
			return client, banner, err
		}
		if err != nil {
			return nil, "", fmt.Errorf("proxy jump %d %s: %w", i+1, endpoint.address(), err)
		}
		conn.addCloser(client)
		parent, hop = client, endpoint
	}
}

func (conn *Conn) openEndpoint(parent *ssh.Client, hop, destination Endpoint) (net.Conn, error) {
	var wire net.Conn
	var err error
	if parent == nil {
		wire, err = conn.dialTCP(destination)
		if err != nil {
			return nil, fmt.Errorf("connect to %s: %w", destination.address(), err)
		}
	} else {
		if relay, ok := conn.config.Relays[destination]; ok {
			wire, err = conn.dialRelay(parent, hop, relay, destination)
		} else {
			wire, err = conn.dialThrough(parent, destination.address())
		}
		if err != nil {
			return nil, fmt.Errorf("connect to %s through %s: %w", destination.address(), hop.address(), err)
		}
	}
	return wire, nil
}

func (conn *Conn) detectSystem(client *ssh.Client, serverVersion string) {
	system, confirmed := conn.detectRemoteSystem(client, serverVersion)
	if system == SystemUnknown || conn.ctx.Err() != nil {
		return
	}
	conn.mu.Lock()
	s := &conn.status
	changed := s.Phase == PhaseConnected && (s.System != system || s.SystemProvisional == confirmed)
	if changed {
		s.System, s.SystemProvisional = system, !confirmed
		s.Version++
	}
	conn.mu.Unlock()
	if changed {
		conn.notify()
	}
}

// dialTCP opens the first connection of a route: straight to the endpoint, or
// through the outbound proxy when one is set for it.
func (conn *Conn) dialTCP(endpoint Endpoint) (net.Conn, error) {
	address := endpoint.address()
	if conn.config.Proxy.Uses(address) {
		return conn.config.Proxy.DialAs(conn.ctx, conn.config.DialTimeout, address, endpoint.User)
	}
	dialer := net.Dialer{Timeout: conn.config.DialTimeout}
	return dialer.DialContext(conn.ctx, "tcp", address)
}

func (conn *Conn) beginEndpoint(endpoint Endpoint, role EndpointRole) {
	conn.update(func(status *Status) {
		conn.lastMethod = ""
		*status = Status{
			Version: status.Version, ConnectionGeneration: status.ConnectionGeneration,
			Phase: PhaseConnecting, Endpoint: endpoint, EndpointRole: role,
		}
	})
}

func (conn *Conn) handshake(endpoint Endpoint, role EndpointRole, socket net.Conn, known *hostKeys) (*ssh.Client, string, error) {
	stop := context.AfterFunc(conn.ctx, func() { _ = socket.Close() })
	defer stop()

	isTarget := role == EndpointTarget
	policy := conn.config.authenticationFor(endpoint)
	inspect := isTarget && conn.config.InspectHostKey
	if !inspect && policy.Methods&AuthKerberos != 0 && !KerberosAvailable {
		_ = socket.Close()
		return nil, "", errors.New("Kerberos authentication is not available in this build")
	}

	address := endpoint.address()
	algorithms := conn.config.Algorithms[address]
	config := ssh.ClientConfig{
		ClientVersion: "SSH-2.0-SshSail",
		User:          endpoint.User,
		Config: ssh.Config{
			KeyExchanges: algorithms.KeyExchanges,
			Ciphers:      algorithms.Ciphers,
			MACs:         algorithms.MACs,
		},
		HostKeyAlgorithms: hostKeyAlgorithms(known.algorithms(address), algorithms.HostKeys),
		HostKeyCallback:   conn.hostVerifier(known),
		BannerCallback: func(banner string) error {
			conn.update(func(s *Status) { s.Banner = banner })
			return nil
		},
	}
	exchange := authExchange{conn: conn}
	if inspect {
		config.HostKeyCallback = func(host string, remote net.Addr, key ssh.PublicKey) error {
			if err := known.check(host, remote, key); !isHostKeyDecision(err) {
				return err
			}
			return &ObservedHostKey{Address: host, Key: key}
		}
	} else {
		exchange.configure(endpoint, policy, &config)
	}

	keepAlive := conn.keepAliveFor(endpoint)
	tcp := (keepAlive.UseTCP || isTarget && conn.config.InteractiveOnly) &&
		configureTCPKeepAlive(socket, keepAlive)
	if isTarget {
		conn.mu.Lock()
		conn.tcpKeepAlive = tcp
		conn.mu.Unlock()
	}
	var monitor *aliveSocket
	wire := socket
	if !tcp && keepAlive.Interval > 0 && keepAlive.CountMax != nil {
		monitor = &aliveSocket{Conn: socket, received: make(chan struct{}, 1)}
		wire = monitor
	}

	connection, channels, requests, err := ssh.NewClientConn(wire, address, &config)
	if err != nil {
		_ = socket.Close()
		return nil, "", handshakeError(err, exchange.rounds)
	}
	if policy.RequirePublicKey && conn.lastMethod == "" {
		_ = connection.Close()
		return nil, "", fmt.Errorf("%w: server bypassed public key authentication", ErrAuthFailed)
	}
	client := ssh.NewClient(connection, channels, requests)
	if negotiated, ok := negotiatedFrom(connection); ok {
		conn.update(func(s *Status) { s.Negotiated = negotiated })
	}
	if monitor != nil {
		conn.startCountKeepAlive(client, monitor, keepAlive, isTarget)
	}
	return client, string(connection.ServerVersion()), nil
}

// Rekey callbacks use the key accepted at startup, including trust-once
// decisions. A different key can only be used if it was already trusted.
func (conn *Conn) hostVerifier(trust *hostKeys) ssh.HostKeyCallback {
	var activeKey []byte
	return func(host string, remote net.Addr, key ssh.PublicKey) error {
		wire := key.Marshal()
		if activeKey == nil {
			if err := conn.verifyHostKey(trust, host, remote, key); err != nil {
				return err
			}
			activeKey = wire
			conn.resumeAuthentication()
			return nil
		}
		if !bytes.Equal(wire, activeKey) {
			if err := trust.check(host, remote, key); err != nil {
				return fmt.Errorf("%w during key exchange: %w", ErrHostKeyChanged, err)
			}
			activeKey = wire
		}
		return nil
	}
}

func (cfg Config) authenticationFor(endpoint Endpoint) Authentication {
	policy, found := cfg.Authentication[endpoint]
	if !found {
		policy = Authentication{
			IdentityFiles:           cfg.IdentityFiles,
			AdditionalIdentityFiles: cfg.AdditionalIdentityFiles,
			Agent:                   cfg.Agent,
		}
	}
	return policy
}

func handshakeError(err error, passwordRounds int) error {
	if errors.Is(err, ErrHostKeyRejected) || errors.Is(err, ErrHostKeyChanged) ||
		errors.Is(err, ErrCanceled) || errors.Is(err, ErrAuthFailed) {
		return err
	}
	switch message := strings.ToLower(err.Error()); {
	case strings.Contains(message, "too many authentication failures"):
		return fmt.Errorf("%w: %w: %w", ErrTooManyAuthAttempts, ErrAuthFailed, err)
	case passwordRounds >= maxPasswordAttempts, errors.Is(err, errKeyLocked),
		strings.Contains(message, "unable to authenticate"),
		strings.Contains(message, "no supported methods remain"):
		return fmt.Errorf("%w: %w", ErrAuthFailed, err)
	}
	return err
}

func (conn *Conn) addCloser(closer io.Closer) {
	conn.mu.Lock()
	accept := !conn.closersClosed
	if accept {
		conn.closers = append(conn.closers, closer)
	}
	conn.mu.Unlock()
	if !accept {
		_ = closer.Close()
	}
}

func (conn *Conn) closeAuxiliary() {
	conn.mu.Lock()
	closers := conn.closers
	conn.closers = nil
	conn.closersClosed = true
	conn.mu.Unlock()
	for _, closer := range slices.Backward(closers) {
		_ = closer.Close()
	}
	conn.agentmu.Lock()
	conn.agentClient, conn.agentForwardClient = nil, nil
	conn.agentmu.Unlock()
	conn.x11mu.Lock()
	conn.x11client, conn.x11 = nil, nil
	conn.x11mu.Unlock()
}
