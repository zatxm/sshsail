package nla

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
)

const (
	MaxCredSSPVersion = 6
	maxTSRequestBody  = 512 << 10
)

var (
	ErrCredentialsFatal       = errors.New("credentials rejected")
	ErrNegotiateToken         = errors.New("token negotiation failed")
	ErrCredentialsSent        = errors.New("failed after credentials were sent")
	ErrClosedAfterCredentials = errors.New("the server closed the connection after the credentials were sent; the password may be wrong, or the server may not accept this client's NLA handshake")
)

type tsRequest struct {
	Version     int         `asn1:"explicit,tag:0"`
	NegoTokens  []negoToken `asn1:"explicit,optional,tag:1"`
	AuthInfo    []byte      `asn1:"explicit,optional,tag:2"`
	PubKeyAuth  []byte      `asn1:"explicit,optional,tag:3"`
	ErrorCode   int64       `asn1:"explicit,optional,tag:4"`
	ClientNonce []byte      `asn1:"explicit,optional,tag:5"`
}

type negoToken struct {
	Data []byte `asn1:"explicit,tag:0"`
}

func Authenticate(conn *tls.Conn, log *slog.Logger, host, domain, user, password string, version int) error {
	return authenticate(conn, log, host, domain, user, password, version, false)
}

func AuthenticateRawNTLM(conn *tls.Conn, log *slog.Logger, host, domain, user, password string, version int) error {
	return authenticate(conn, log, host, domain, user, password, version, true)
}

func authenticate(conn *tls.Conn, log *slog.Logger, host, domain, user, password string, version int, raw bool) (err error) {
	// A partial Authenticate write can already count as a logon. Once that
	// write starts, the caller must neither retry nor renegotiate security.
	submitted := false
	defer func() {
		if err == nil {
			return
		}
		if submitted {
			err = fmt.Errorf("%w: %w", ErrCredentialsSent, err)
		} else if !errors.Is(err, ErrCredentialsFatal) {
			err = fmt.Errorf("%w: %w", ErrNegotiateToken, err)
		}
	}()
	if version < 2 || version > MaxCredSSPVersion {
		return fmt.Errorf("unsupported CredSSP version %d", version)
	}
	peer := conn.ConnectionState().PeerCertificates
	if len(peer) == 0 {
		return errors.New("missing CredSSP peer certificate")
	}
	key, err := certificateKey(peer[0])
	if err != nil {
		return err
	}

	negotiate := ntlmNegotiate()
	offer := negotiate
	var mechanisms []byte
	if !raw {
		offer, mechanisms, err = offerMechanism(negotiate)
		if err != nil {
			return fmt.Errorf("encoding SPNEGO offer: %w", err)
		}
	}
	if err := sendTSRequest(conn, tsRequest{Version: version, NegoTokens: []negoToken{{offer}}}); err != nil {
		return fmt.Errorf("sending CredSSP negotiation: %w", err)
	}
	challenge, err := receiveTSRequest(conn, false)
	if err != nil {
		return fmt.Errorf("reading CredSSP challenge: %w", err)
	}
	if len(challenge.NegoTokens) != 1 {
		return errors.New("CredSSP challenge must contain one negotiation token")
	}

	challengeToken := challenge.NegoTokens[0].Data
	exchangeMIC := false
	if !raw {
		reply, err := parseMechanismReply(challengeToken)
		if err != nil {
			return fmt.Errorf("reading SPNEGO challenge: %w", err)
		}
		if reply.state == spnegoReject {
			return errors.New("SPNEGO negotiation rejected")
		}
		challengeToken = reply.token
		exchangeMIC = reply.state == spnegoRequestMIC
	}

	auth, sessionKey, flags, err := buildNTLMAuth(negotiate, challengeToken, "TERMSRV/"+host, domain, user, password, tlsEndpointBinding(peer[0]))
	if err != nil {
		return fmt.Errorf("building NTLM credentials: %w", err)
	}
	send := ntlmKeys(sessionKey, flags, "client-to-server")
	recv := ntlmKeys(sessionKey, flags, "server-to-client")
	if !raw {
		mic := send.mechanismMIC(mechanisms)
		auth, err = mechanismResponse(auth, mic[:])
		if err != nil {
			return fmt.Errorf("encoding SPNEGO authentication: %w", err)
		}
		send.seq, recv.seq = 1, 1
	}

	// TSRequest always advertises this client's version. The lower of the two
	// versions determines how the TLS public key is bound into the exchange.
	useNonce := min(version, challenge.Version) >= 5
	binding, replyBinding := key, incrementPublicKey(key)
	request := tsRequest{Version: version, NegoTokens: []negoToken{{auth}}}
	if useNonce {
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return fmt.Errorf("generating CredSSP nonce: %w", err)
		}
		request.ClientNonce = nonce[:]
		binding = publicKeyHash("Client-To-Server", nonce[:], key)
		replyBinding = publicKeyHash("Server-To-Client", nonce[:], key)
	}

	if !exchangeMIC {
		request.PubKeyAuth = send.wrap(binding)
	}
	submitted = true
	if err := sendTSRequest(conn, request); err != nil {
		return fmt.Errorf("sending NTLM authentication: %w", err)
	}
	if exchangeMIC {
		final, err := receiveTSRequest(conn, true)
		if err != nil {
			return fmt.Errorf("reading final SPNEGO response: %w", err)
		}
		if err := verifyMechanism(final.NegoTokens, mechanisms, &recv); err != nil {
			return err
		}
		if err := sendTSRequest(conn, tsRequest{Version: version, ClientNonce: request.ClientNonce, PubKeyAuth: send.wrap(binding)}); err != nil {
			return fmt.Errorf("sending CredSSP public key binding: %w", err)
		}
	}

	final, err := receiveTSRequest(conn, true)
	if err != nil {
		return fmt.Errorf("reading CredSSP public key binding: %w", err)
	}
	proof, err := recv.unwrap(final.PubKeyAuth)
	if err != nil {
		return fmt.Errorf("checking CredSSP public key binding: %w", err)
	}
	if !hmac.Equal(proof, replyBinding) {
		return errors.New("CredSSP public key binding does not match the TLS certificate")
	}

	credentials, err := passwordCredentials(domain, user, password)
	if err != nil {
		return err
	}
	defer clear(credentials)
	err = sendTSRequest(conn, tsRequest{Version: version, ClientNonce: request.ClientNonce, AuthInfo: send.wrap(credentials)})
	if err != nil {
		return fmt.Errorf("delegating CredSSP credentials: %w", err)
	}
	if log != nil {
		log.Debug("CredSSP handshake complete", "clientVersion", version, "serverVersion", challenge.Version, "rawNTLM", raw)
	}
	return nil
}

func verifyMechanism(tokens []negoToken, list []byte, recv *ntlmDirection) error {
	if len(tokens) == 0 {
		return nil
	}
	if len(tokens) != 1 {
		return errors.New("unexpected number of final SPNEGO tokens")
	}
	reply, err := parseMechanismReply(tokens[0].Data)
	if err != nil {
		return fmt.Errorf("decoding final SPNEGO response: %w", err)
	}
	if reply.state > 0 {
		return fmt.Errorf("SPNEGO negotiation did not complete (state %d)", reply.state)
	}
	if len(reply.mic) != 0 {
		expected := recv.mechanismMIC(list)
		if !hmac.Equal(reply.mic, expected[:]) {
			return errors.New("invalid server SPNEGO mechanism MIC")
		}
	}
	return nil
}

func passwordCredentials(domain, user, password string) ([]byte, error) {
	pass := unicodeLE(password)
	defer clear(pass)
	plain, err := asn1.Marshal(struct {
		Domain   []byte `asn1:"explicit,tag:0"`
		User     []byte `asn1:"explicit,tag:1"`
		Password []byte `asn1:"explicit,tag:2"`
	}{unicodeLE(domain), unicodeLE(user), pass})
	if err != nil {
		return nil, fmt.Errorf("encoding CredSSP password: %w", err)
	}
	defer clear(plain)
	return asn1.Marshal(struct {
		Type  int    `asn1:"explicit,tag:0"`
		Value []byte `asn1:"explicit,tag:1"`
	}{1, plain})
}

func certificateKey(cert *x509.Certificate) ([]byte, error) {
	var spki struct {
		Algorithm asn1.RawValue
		Key       asn1.BitString
	}
	if err := unmarshalExact(cert.RawSubjectPublicKeyInfo, &spki); err != nil {
		return nil, fmt.Errorf("reading CredSSP certificate public key: %w", err)
	}
	if len(spki.Key.Bytes) == 0 || spki.Key.BitLength != len(spki.Key.Bytes)*8 {
		return nil, errors.New("invalid CredSSP certificate public key")
	}
	return spki.Key.Bytes, nil
}

func incrementPublicKey(key []byte) []byte {
	out := bytes.Clone(key)
	for i := range out {
		out[i]++
		if out[i] != 0 {
			break
		}
	}
	return out
}

func publicKeyHash(direction string, nonce, key []byte) []byte {
	h := sha256.New()
	h.Write([]byte("CredSSP " + direction + " Binding Hash\x00"))
	h.Write(nonce)
	h.Write(key)
	return h.Sum(nil)
}

// RFC 5929 defines the certificate digest. NTLM takes an MD5 over the
// serialized GSS channel bindings, which include this digest as app data.
func tlsEndpointBinding(cert *x509.Certificate) [16]byte {
	var digest [64]byte
	var n int
	switch cert.SignatureAlgorithm {
	case x509.SHA384WithRSA, x509.SHA384WithRSAPSS, x509.ECDSAWithSHA384:
		sum := sha512.Sum384(cert.Raw)
		n = copy(digest[:], sum[:])
	case x509.SHA512WithRSA, x509.SHA512WithRSAPSS, x509.ECDSAWithSHA512:
		digest = sha512.Sum512(cert.Raw)
		n = len(digest)
	default:
		sum := sha256.Sum256(cert.Raw)
		n = copy(digest[:], sum[:])
	}
	const label = "tls-server-end-point:"
	var bindings [20 + len(label) + 64]byte
	binary.LittleEndian.PutUint32(bindings[16:], uint32(len(label)+n))
	copy(bindings[20:], label)
	copy(bindings[20+len(label):], digest[:n])
	return md5.Sum(bindings[:20+len(label)+n])
}

func unmarshalExact(data []byte, value any) error {
	rest, err := asn1.Unmarshal(data, value)
	if err == nil && len(rest) != 0 {
		return errors.New("trailing ASN.1 data")
	}
	return err
}

func readTSRequest(r io.Reader) (tsRequest, error) {
	var req tsRequest
	var header [5]byte
	if _, err := io.ReadFull(r, header[:2]); err != nil {
		return req, err
	}
	if header[0] != 0x30 {
		return req, errors.New("CredSSP request is not a DER sequence")
	}
	headerLen := 2
	n := int(header[1])
	if n >= 128 {
		lengthBytes := n & 127
		if lengthBytes == 0 || lengthBytes > len(header)-2 {
			return req, errors.New("invalid CredSSP DER length")
		}
		headerLen += lengthBytes
		if _, err := io.ReadFull(r, header[2:headerLen]); err != nil {
			return req, err
		}
		n = 0
		for _, b := range header[2:headerLen] {
			n = n<<8 | int(b)
		}
		if n < 128 || header[2] == 0 {
			return req, errors.New("noncanonical CredSSP DER length")
		}
	}
	if n > maxTSRequestBody {
		return req, errors.New("CredSSP request is too large")
	}
	buf := make([]byte, headerLen+n)
	copy(buf, header[:headerLen])
	if _, err := io.ReadFull(r, buf[headerLen:]); err != nil {
		return req, err
	}
	err := unmarshalExact(buf, &req)
	return req, err
}

func sendTSRequest(w io.Writer, req tsRequest) error {
	data, err := asn1.Marshal(req)
	if err != nil {
		return err
	}
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func receiveTSRequest(r io.Reader, submitted bool) (tsRequest, error) {
	req, err := readTSRequest(r)
	if err != nil {
		var network net.Error
		var alert tls.AlertError
		if submitted && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.As(err, &network) || errors.As(err, &alert)) {
			err = fmt.Errorf("%w: %w", ErrClosedAfterCredentials, err)
		}
		return req, err
	}
	if req.ErrorCode != 0 {
		return req, credSSPStatus(uint32(req.ErrorCode))
	}
	if req.Version < 2 {
		return req, fmt.Errorf("invalid peer CredSSP version %d", req.Version)
	}
	return req, nil
}

func credSSPStatus(code uint32) error {
	switch code {
	case 0xc0000064, 0xc000006a, 0xc000006d, 0xc000006e, 0xc000006f,
		0xc0000070, 0xc0000071, 0xc0000072, 0xc000015b, 0xc0000193,
		0xc0000224, 0xc0000234, 0x8009030c:
		return fmt.Errorf("%w (CredSSP status 0x%08X)", ErrCredentialsFatal, code)
	default:
		return fmt.Errorf("CredSSP status 0x%08X", code)
	}
}
