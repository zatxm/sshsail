package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/otp"
	"github.com/zatxm/sshsail/internal/sshconn"
	"github.com/zatxm/sshsail/internal/termsize"
	"github.com/zatxm/sshsail/internal/x11fwd"
)

func (p Profile) nativeSSH() bool {
	return p.authMethod() != "openssh" && !(p.authMethod() == "gssapi" && !sshconn.KerberosAvailable)
}

// Look up OpenSSH aliases without starting a remote session. Direct hosts also
// work on machines where the optional system client has not been installed.
func sshEndpoint(ctx context.Context, p Profile) sshconn.Endpoint {
	ep := sshconn.Endpoint{Host: p.Address, Port: uint16(p.Port), User: p.User}
	args := []string{"-G"}
	if p.Port > 0 {
		args = append(args, "-p", strconv.Itoa(p.Port))
	}
	if p.User != "" {
		args = append(args, "-l", p.User)
	}
	var out strings.Builder
	child := backgroundSSH(ctx, append(args, "--", p.Address)...)
	child.Stdout = &boundedText{dst: &out, left: 128 << 10}
	if child.Run() == nil {
		ep = readOpenSSHConfig(ep, out.String())
	}
	if ep.User == "" {
		if u, err := user.Current(); err == nil {
			ep.User = u.Username
			if runtime.GOOS == "windows" {
				_, v, ok := strings.Cut(ep.User, "\\")
				if ok {
					ep.User = v
				}
			}
		}
	}
	if ep.Port == 0 {
		ep.Port = 22
	}
	return ep
}

func readOpenSSHConfig(ep sshconn.Endpoint, output string) sshconn.Endpoint {
	for line := range strings.SplitSeq(output, "\n") {
		k, v, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v) // OpenSSH on Windows writes CRLF.
		switch k {
		case "hostname":
			ep.Host = v
		case "user":
			ep.User = v
		case "port":
			if n, err := strconv.ParseUint(v, 10, 16); err == nil {
				ep.Port = uint16(n)
			}
		}
	}
	return ep
}

func sshAuthentication(p Profile) (sshconn.Authentication, error) {
	a := sshconn.Authentication{IdentitiesOnly: p.IdentitiesOnly}
	switch p.authMethod() {
	case "password":
		a.Methods = sshconn.AuthPassword | sshconn.AuthKeyboardInteractive
	case "interactive":
		a.Methods = sshconn.AuthKeyboardInteractive
	case "gssapi":
		a.Methods = sshconn.AuthKerberos
	case "agent":
		a.Methods = sshconn.AuthPublicKey
		a.Agent = true
		a.IdentityFiles = []string{}
	case "key", "auto", "openssh":
		a.Agent = p.authMethod() != "key"
		if !a.Agent {
			a.Methods = sshconn.AuthPublicKey | sshconn.AuthKeyboardInteractive
			a.RequirePublicKey = true
		}
		switch {
		case p.Identity != "":
			a.IdentityFiles = []string{sshconn.StoredKeyPrefix + p.Identity}
		case p.Key != "":
			a.IdentityFiles = []string{p.Key}
		default:
			keys, err := identities()
			if err != nil {
				return a, err
			}
			if len(keys) > 0 {
				for _, k := range keys {
					a.IdentityFiles = append(a.IdentityFiles, sshconn.StoredKeyPrefix+k.ID)
				}
				home, _ := os.UserHomeDir()
				for _, n := range []string{"id_ed25519", "id_ecdsa", "id_rsa", "id_ed25519_sk", "id_ecdsa_sk"} {
					path := filepath.Join(home, ".ssh", n)
					if _, e := os.Stat(path); e == nil {
						a.IdentityFiles = append(a.IdentityFiles, path)
					}
				}
			}
		}
	}
	return a, nil
}

func nativeSSHConnect(ctx context.Context, p Profile, interactive, test bool) (*sshconn.Conn, sshconn.Endpoint, error) {
	return nativeSSHConnection(ctx, p, interactive, test, "")
}

func nativeSSHConnection(ctx context.Context, p Profile, interactive, test bool, inspectAddress string) (*sshconn.Conn, sshconn.Endpoint, error) {
	inspect := inspectAddress != ""
	if !inspect {
		var err error
		p, err = loadCredentialProfile(p, !test)
		if err != nil {
			return nil, sshconn.Endpoint{}, err
		}
	}
	ep := sshEndpoint(ctx, p)
	if inspect && !strings.EqualFold(inspectAddress, net.JoinHostPort(ep.Host, strconv.Itoa(int(ep.Port)))) {
		return nil, ep, errors.New(connectionText(ctx, "实际连接地址与所选主机不一致"))
	}
	trust, err := p.sshTrustFile()
	if err != nil {
		return nil, ep, err
	}
	proxy, err := p.proxy()
	if err != nil {
		return nil, ep, err
	}
	notify := make(chan struct{}, 1)
	cfg := sshconn.Config{Host: ep.Host, Port: ep.Port, User: ep.User, KnownHostsPath: trust,
		InspectHostKey: inspect,
		DialTimeout:    12 * time.Second, PrimaryShell: interactive, NoProbes: true, InteractiveOnly: p.InteractiveOnly, Proxy: proxy, Authentication: map[sshconn.Endpoint]sshconn.Authentication{}, Algorithms: map[string]sshconn.Algorithms{},
		Notify: func() {
			select {
			case notify <- struct{}{}:
			default:
			}
		}}
	profiles := map[sshconn.Endpoint]Profile{ep: p}
	route, err := hostRoute(p)
	if err != nil {
		return nil, ep, err
	}
	for _, hop := range route {
		hop, err = loadCredentialProfile(hop, true)
		if err != nil {
			return nil, ep, err
		}
		endpoint := sshEndpoint(ctx, hop)
		if _, repeat := profiles[endpoint]; repeat {
			return nil, ep, errors.New("SSH跳板形成循环")
		}
		profiles[endpoint] = hop
		cfg.ProxyJumps = append(cfg.ProxyJumps, endpoint)
	}
	for endpoint, profile := range profiles {
		if !inspect || endpoint != ep {
			a, e := sshAuthentication(profile)
			if e != nil {
				return nil, ep, e
			}
			cfg.Authentication[endpoint] = a
		}
		switch profile.AlgorithmMode {
		case "兼容":
			cfg.Algorithms[net.JoinHostPort(endpoint.Host, strconv.Itoa(int(endpoint.Port)))] = sshconn.CompatibleAlgorithms()
		case "自定义":
			algs, e := sshconn.ParseAlgorithms(profile.Algorithms)
			if e != nil {
				return nil, ep, e
			}
			cfg.Algorithms[net.JoinHostPort(endpoint.Host, strconv.Itoa(int(endpoint.Port)))] = algs
		}
	}
	if p.KeepAlive > 0 {
		cfg.KeepAlive.Interval = time.Duration(p.KeepAlive) * time.Second
		cfg.KeepAlive.Timeout = 12 * time.Second
	}
	cfg.StoredKey = func(ref string) ([]byte, error) {
		_, s, e := identityMaterial(strings.TrimPrefix(ref, sshconn.StoredKeyPrefix))
		clear(s.Passphrase)
		return s.Private, e
	}
	cfg.StoredCertificate = func(ref string) ([]byte, error) {
		r, e := readIdentity(strings.TrimPrefix(ref, sshconn.StoredKeyPrefix))
		return []byte(r.Certificate), e
	}
	conn := sshconn.Dial(cfg)
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	var last uint64
	for {
		st := conn.Status()
		if st.Version != last {
			last = st.Version
			switch st.Phase {
			case sshconn.PhaseConnected:
				ok = true
				return conn, ep, nil
			case sshconn.PhaseFailed, sshconn.PhaseClosed:
				if st.Err != nil {
					return nil, ep, st.Err
				}
				return nil, ep, errors.New("SSH连接已关闭")
			case sshconn.PhaseHostKeyPrompt:
				k := st.HostKey
				if test && !canPromptSyncTrust(ctx) {
					return nil, ep, fmt.Errorf(connectionText(ctx, "尚未信任主机%s的指纹%s"), k.Address, k.Fingerprint)
				}
				message := k.Address + "\n" + k.Type + "  " + k.Fingerprint
				title := "SSH主机指纹"
				choices := []string{"仅信任本次", "信任并保存"}
				if test {
					title = "备份主机指纹"
					if k.KnownHost && ctx.Value(sshSyncMethod{}) != "probe" {
						return nil, ep, fmt.Errorf(connectionText(ctx, "备份主机%s的密钥已改变，请通过“测试连接”核对新指纹。"), k.Address)
					}
					// A backup can open separate connections for reading and writing.
					choices = choices[1:]
				}
				if k.Changed || test && k.KnownHost {
					message += "\n" + connectionText(ctx, "此主机的密钥已改变。请核对新指纹。")
				}
				choice, _, e := authDialog(ctx, title, message, nil, choices)
				if test && errors.Is(e, context.Canceled) && ctx.Err() == nil {
					return nil, ep, errors.New(connectionText(ctx, "未信任此服务器"))
				}
				if e != nil {
					return nil, ep, e
				}
				conn.TrustHostKey(choice == "信任并保存")
			case sshconn.PhaseKeyPassphrasePrompt:
				var answer string
				if sshconn.IsStoredKey(st.IdentityPath) {
					_, s, e := identityMaterial(strings.TrimPrefix(st.IdentityPath, sshconn.StoredKeyPrefix))
					if e != nil {
						return nil, ep, e
					}
					answer = string(s.Passphrase)
					clear(s.Private)
					clear(s.Passphrase)
				} else if profile := profiles[st.Endpoint]; st.Attempt == 1 && profile.Key != "" && st.IdentityPath == profile.Key {
					answer = profile.trialKeyPass
					if answer == "" {
						var e error
						answer, e = readLoginSecret("keypass-", profile.KeyPassRef)
						if e != nil && !errors.Is(e, keyring.ErrNotFound) {
							return nil, ep, e
						}
					}
				}
				if answer == "" || st.Attempt > 1 {
					if test {
						if st.Attempt > 1 {
							return nil, ep, errors.New("无法解锁私钥")
						}
						return nil, ep, errors.New("需要私钥口令")
					}
					var e error
					answer, e = systemPrompt(ctx, "passphrase", connectionText(ctx, "SSH私钥口令"), st.IdentityPath)
					if e != nil {
						return nil, ep, e
					}
				}
				conn.SubmitKeyPassphrase(answer)
			case sshconn.PhasePasswordPrompt:
				profile := profiles[st.Endpoint]
				answers := make([]string, len(st.Questions))
				var missing []int
				var questions []sshconn.Question
				for i, q := range st.Questions {
					passwordQuestion := q.Text == "" || strings.Contains(strings.ToLower(q.Text), "password") || strings.Contains(q.Text, "密码")
					if profile.OTPRef != "" && otp.LooksLikeQuestion(q.Text) && (!test || ctx.Value(sshSyncMethod{}) != nil) {
						answers[i], err = hostOTP(ctx, profile.OTPRef)
					} else if profile.trialPassword != "" && test && st.Attempt <= 1 && passwordQuestion {
						answers[i] = profile.trialPassword
					} else if profile.Secret != "" && st.Attempt <= 1 && passwordQuestion {
						answers[i], err = credentials.Get("password-" + profile.Secret)
					} else {
						err = keyring.ErrNotFound
					}
					if errors.Is(err, keyring.ErrNotFound) {
						if test {
							return nil, ep, errors.New("需要交互验证")
						}
						if q.Text == "" {
							q.Text = st.Endpoint.User + "@" + st.Endpoint.Host + " 密码"
						}
						missing = append(missing, i)
						questions = append(questions, q)
						err = nil
					} else if err != nil {
						return nil, ep, err
					}
				}
				if len(missing) > 0 {
					_, result, e := authDialog(ctx, "SSH认证", st.Endpoint.User+"@"+st.Endpoint.Host, questions, []string{"登录"})
					if e != nil {
						return nil, ep, e
					}
					for i, v := range result {
						answers[missing[i]] = v
					}
				}
				conn.SubmitAnswers(answers)
			}
		}
		select {
		case <-ctx.Done():
			return nil, ep, ctx.Err()
		case <-notify:
		case <-conn.Done():
			if e := conn.Status().Err; e != nil {
				return nil, ep, e
			}
			return nil, ep, errors.New("SSH连接已结束")
		}
	}
}

type nativeShell struct {
	*sshconn.Shell
	conn *sshconn.Conn
}

func (l nativeShell) send(b []byte) bool { return l.Write(b) }
func (l nativeShell) resize(c, r int)    { l.Resize(termsize.Size{Cols: c, Rows: r}) }
func (l nativeShell) close()             { l.conn.Cancel(); l.Shell.Close() }

func loginCommandInput(commands string) []byte {
	var input []byte
	for line := range strings.FieldsFuncSeq(commands, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if strings.TrimSpace(line) != "" {
			input = append(input, line...)
			input = append(input, '\r')
		}
	}
	return input
}

func startNativeShell(ctx context.Context, p Profile, wake func()) (networkTerminal, error) {
	conn, _, err := nativeSSHConnect(ctx, p, true, false)
	if err != nil {
		return nil, err
	}
	cfg := sshconn.ShellConfig{Cols: 80, Rows: 24, Term: "xterm-256color", Notify: wake, AgentForward: p.ForwardAgent, SkipUTF8Locale: p.Encoding != "" && p.Encoding != "UTF-8"}
	if p.X11 {
		x := x11fwd.CurrentEnviron()
		cfg.X11 = &x
	}
	shell, err := conn.OpenShell(cfg)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if input := loginCommandInput(p.LoginCommand); len(input) != 0 && !shell.Write(input) {
		shell.Close()
		conn.Close()
		return nil, errors.New(connectionText(ctx, "无法发送登录后命令"))
	}
	return nativeShell{shell, conn}, nil
}
