package rdp

import "errors"

var (
	ErrNoHost                 = errors.New("RDP requires a host")
	ErrConnectionFailed       = errors.New("RDP transport could not connect")
	ErrNegotiationFailed      = errors.New("RDP security negotiation failed")
	ErrTLSFailed              = errors.New("RDP TLS handshake failed")
	ErrAuthFailed             = errors.New("RDP logon failed")
	ErrMCSConnectFailed       = errors.New("RDP domain setup failed")
	ErrMCSChannelJoinFailed   = errors.New("RDP channel join failed")
	ErrSecurityExchangeFailed = errors.New("RDP standard security setup failed")
	ErrLicensingFailed        = errors.New("RDP licensing exchange failed")
	ErrCapabilitiesFailed     = errors.New("RDP desktop activation failed")
	ErrFinalizationFailed     = errors.New("RDP desktop did not finish activating")
	ErrDisconnected           = errors.New("RDP server disconnected")
	ErrNotConnected           = errors.New("RDP connection is unavailable")
	ErrReconnectFailed        = errors.New("RDP reconnect failed")
	ErrMonitorPrimaryCount    = errors.New("RDP layout requires one primary monitor")
	ErrMonitorPrimaryPosition = errors.New("RDP primary monitor must start at (0,0)")
	ErrCertificateRejected    = errors.New("RDP server certificate was rejected")
	ErrServerRedirect         = errors.New("RDP server redirected the session")
)
