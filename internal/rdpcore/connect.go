package rdp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/nla"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/tpkt"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/x224"
)

const enhancedSecurity = x224.ProtocolSSL | x224.ProtocolHybrid

// Connect advances the connection through the MS-RDPBCGR initialization
// phases. The packet reader takes ownership after finalization succeeds.
func (c *Client) Connect() (err error) {
	c.connectMu.Lock()
	defer c.connectMu.Unlock()
	c.closeMu.Lock()
	unavailable := c.closed || c.State() == StateConnected
	if c.receiveLoopDone != nil && !c.reconnecting {
		select {
		case <-c.receiveLoopDone:
		default:
			unavailable = true
		}
	}
	c.closeMu.Unlock()
	if unavailable {
		return ErrNotConnected
	}
	defer func() {
		if err == nil {
			return
		}
		c.closeMu.Lock()
		c.closeTransportLocked()
		if !c.closed && !c.reconnecting {
			c.closed = true
			close(c.stopping)
		}
		c.closeMu.Unlock()
		c.releaseConnection()
	}()

	if err = c.openSecurity(); err != nil {
		return err
	}
	stages := [...]struct {
		state ConnectionState
		run   func() error
	}{
		{StateMCSConnect, c.joinDomain},
		{StateSecurityExchange, c.sendLogin},
		{StateLicensing, c.handleLicensing},
		{StateCapabilities, c.activateFirstDesktop},
		{StateFinalization, c.handleFinalization},
	}
	for _, stage := range stages {
		c.setState(stage.state)
		if err = stage.run(); err != nil {
			return err
		}
	}
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return ErrNotConnected
	}
	done := make(chan struct{})
	c.receiveLoopDone = done
	c.setState(StateConnected)
	c.closeMu.Unlock()
	go c.receiveLoop(done)
	return nil
}

func (c *Client) activateFirstDesktop() error {
	c.framebufMu.Lock()
	c.framebuf = NewFramebuffer(int(c.opts.Width), int(c.opts.Height))
	c.framebufMu.Unlock()
	c.bitmapCache.Init([orders.NumBitmapCaches]int{600, 600, 2048, 4096, 2048})
	c.desktopSaveBuf = orders.DesktopSaveCache{}
	return c.handleCapabilitiesExchange()
}

func (c *Client) joinDomain() error {
	for _, stage := range [...]func() error{c.mcsConnect, c.mcsErectDomain, c.mcsAttachUser, c.mcsJoinChannels} {
		if err := stage(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) sendLogin() error {
	if err := c.securityExchange(); err != nil {
		return err
	}
	return c.sendClientInfo()
}

func (c *Client) openSecurity() error {
	if c.opts.Security == SecurityStandard {
		return c.dialProtocol(x224.ProtocolRDP, 0)
	}

	err := c.dialProtocol(enhancedSecurity, 0)
	if errors.Is(err, errProtocolRefused) {
		return c.dialProtocol(x224.ProtocolSSL, 0)
	}
	if c.selectedProtocol != x224.ProtocolHybrid {
		return err
	}
	if err == nil {
		err = c.authenticate(nla.MaxCredSSPVersion, 0)
	}

	// Only pre-credential failures can try another combination. Authentication
	// refusals or an explicitly rejected server certificate end the attempt.
	tlsVersions := [...]uint16{tls.VersionTLS13, tls.VersionTLS12, tls.VersionTLS11, tls.VersionTLS10}
	for _, wireVersion := range tlsVersions {
		if !canRetryCredSSP(err) {
			return err
		}
		for _, credVersion := range [...]int{nla.MaxCredSSPVersion, 3, 2} {
			link := c.dialProtocol(enhancedSecurity, wireVersion)
			if errors.Is(link, ErrCertificateRejected) {
				return link
			}
			if link != nil {
				break
			}
			if c.selectedProtocol != x224.ProtocolHybrid {
				return nil
			}
			c.logNla.Debug("retrying CredSSP", "tls", wireVersion, "version", credVersion)
			err = c.authenticate(credVersion, wireVersion)
			if !canRetryCredSSP(err) {
				return err
			}
		}
	}
	c.logNla.Debug("falling back to TLS-only")
	for _, version := range [...]uint16{0, tls.VersionTLS13, tls.VersionTLS12, tls.VersionTLS11, tls.VersionTLS10} {
		if fallback := c.dialProtocol(x224.ProtocolSSL, version); fallback == nil || errors.Is(fallback, ErrCertificateRejected) {
			return fallback
		}
	}
	return err
}

var errProtocolRefused = errors.New("server rejected the requested RDP negotiation mode")

func (c *Client) dialProtocol(protocols uint32, version uint16) error {
	c.setState(StateConnecting)
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return net.ErrClosed
	}
	if c.conn != nil {
		_ = c.conn.Close()
	}
	c.closeMu.Unlock()

	dial := c.opts.Dial
	if dial == nil {
		dialer := net.Dialer{}
		dial = dialer.DialContext
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	addr := net.JoinHostPort(c.opts.Host, strconv.Itoa(c.opts.Port))
	socket, err := dial(ctx, "tcp", addr)
	cancel()
	c.selectedProtocol = x224.ProtocolRDP
	if err != nil {
		return fmt.Errorf("%w: %w", ErrConnectionFailed, err)
	}
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		_ = socket.Close()
		return net.ErrClosed
	}
	c.conn = socket
	c.closeMu.Unlock()
	c.tlsConn = nil
	c.tpktConn = tpkt.NewConn(socket, c.logTpkt)
	c.setState(StateX224Negotiation)
	cookie := c.opts.Cookie
	if cookie == "" {
		cookie = c.opts.Username
	}
	request := x224.ConnectionRequest{Cookie: cookie, SendCookie: true, RequestedProtos: protocols}
	if err := c.tpktConn.Write(request.Encode()); err != nil {
		return fmt.Errorf("send X.224 request: %w", err)
	}
	packet, err := c.tpktConn.Read()
	if err != nil {
		return fmt.Errorf("read X.224 confirmation: %w", err)
	}
	reply, err := x224.DecodeConnectionConfirm(packet)
	if err != nil {
		return fmt.Errorf("decode X.224 confirmation: %w", err)
	}
	if reply.Type == x224.TypeRDPNegFail {
		return fmt.Errorf("%w: %w: %s", ErrNegotiationFailed, errProtocolRefused, x224.FailureReason(reply.FailureCode))
	}
	switch choice := reply.SelectedProto; {
	case choice == x224.ProtocolRDP && protocols == x224.ProtocolRDP:
		return nil
	case (choice == x224.ProtocolSSL || choice == x224.ProtocolHybrid) && protocols&choice != 0:
		c.selectedProtocol = choice
		c.setState(StateTLSHandshake)
		return c.startTLS(version)
	default:
		return fmt.Errorf("%w: server selected unrequested protocol %s", ErrNegotiationFailed, x224.ProtocolName(choice))
	}
}

func (c *Client) startTLS(version uint16) error {
	var refusal error
	config := &tls.Config{
		// RDP endpoints often use private certificates. The app validates the
		// actual certificate against its host record before sending credentials.
		InsecureSkipVerify: true,
		ServerName:         c.opts.Host,
		MinVersion:         tls.VersionTLS10,
	}
	if validate := c.opts.VerifyCertificate; validate != nil {
		config.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				refusal = errors.New("RDP server presented no certificate")
			} else {
				refusal = validate(state.PeerCertificates[0].Raw)
			}
			return refusal
		}
	}
	if version != 0 {
		config.MinVersion, config.MaxVersion = version, version
	} else if c.selectedProtocol == x224.ProtocolHybrid {
		config.MaxVersion = tls.VersionTLS12
	}
	if c.opts.LegacyTLS {
		for _, cipher := range tls.CipherSuites() {
			if cipher.ID >= 0x1301 && cipher.ID <= 0x1303 {
				continue // TLS 1.3 suites do not use this configuration field
			}
			config.CipherSuites = append(config.CipherSuites, cipher.ID)
		}
		config.CipherSuites = append(config.CipherSuites, tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_RSA_WITH_AES_256_GCM_SHA384, tls.TLS_RSA_WITH_AES_128_CBC_SHA,
			tls.TLS_RSA_WITH_AES_256_CBC_SHA, tls.TLS_RSA_WITH_AES_128_CBC_SHA256)
	}
	link := tls.Client(c.conn, config)
	if err := link.Handshake(); err != nil {
		if refusal != nil {
			return fmt.Errorf("%w: %w", ErrCertificateRejected, refusal)
		}
		return fmt.Errorf("%w: %w", ErrTLSFailed, err)
	}
	c.tlsConn = link
	c.tpktConn.SetTCPConn(link)
	return nil
}

func (c *Client) authenticate(version int, wireVersion uint16) error {
	if err := c.credentials(); err != nil {
		return err
	}
	run := func() error {
		c.setState(StateCredSSPAuth)
		authenticate := nla.Authenticate
		if c.rawNTLM {
			authenticate = nla.AuthenticateRawNTLM
		}
		o := c.opts
		return authenticate(c.tlsConn, c.logNla, o.Host, o.Domain, o.Username, o.Password, version)
	}
	err := run()
	if !c.rawNTLM && errors.Is(err, nla.ErrNegotiateToken) {
		c.rawNTLM = true
		if err = c.dialProtocol(enhancedSecurity, wireVersion); err != nil {
			return err
		}
		if c.selectedProtocol != x224.ProtocolHybrid {
			return fmt.Errorf("%w: server declined the CredSSP retry", ErrNegotiationFailed)
		}
		err = run()
	}
	if err == nil {
		c.logNla.Info("CredSSP authentication successful")
		return nil
	}
	if errors.Is(err, nla.ErrCredentialsFatal) {
		return fmt.Errorf("%w: %w", ErrAuthFailed, err)
	}
	return fmt.Errorf("%w: CredSSP: %w", ErrNegotiationFailed, err)
}

func canRetryCredSSP(err error) bool {
	return err != nil && !errors.Is(err, nla.ErrCredentialsFatal) &&
		!errors.Is(err, nla.ErrCredentialsSent) && !errors.Is(err, ErrCertificateRejected) &&
		!errors.Is(err, errPasswordUnavailable)
}

var errPasswordUnavailable = errors.New("RDP password unavailable")

// credentials fills an empty password from AskPassword on first use.
func (c *Client) credentials() error {
	if c.opts.Password != "" || c.opts.AskPassword == nil {
		return nil
	}
	password, err := c.opts.AskPassword()
	if err != nil {
		return fmt.Errorf("%w: %w", errPasswordUnavailable, err)
	}
	c.opts.Password, c.opts.AskPassword = password, nil
	return nil
}
