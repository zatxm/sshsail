package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

const googleDrive = "Google Drive"
const oneDrive = "OneDrive"
const defaultDriveFile = "sshsail-backup.ssbak"
const googleAppScope = "https://www.googleapis.com/auth/drive.appdata"

type driveLogin struct {
	Secret string `json:",omitempty"`
	Token  driveToken
}

func (p syncPrefs) validateDrive() error {
	if strings.TrimSpace(p.User) == "" || strings.ContainsAny(p.User, " /\r\n\t") {
		return errors.New("请输入OAuth客户端ID")
	}
	if !validRemoteFile(p.File) || strings.ContainsAny(p.File, `/:"*?<>|`) || len(p.File) > 200 || strings.HasSuffix(p.File, ".") || strings.HasPrefix(p.File, "~") {
		return errors.New("请输入有效的文件名")
	}
	return nil
}

type driveToken struct {
	AccessToken, RefreshToken string
	Expiry                    time.Time
}
type driveOAuthConfig struct {
	ClientID, ClientSecret, AuthURL, TokenURL, Scope string
}

func (p syncPrefs) driveOAuth(secret string) driveOAuthConfig {
	cfg := driveOAuthConfig{ClientID: p.User, ClientSecret: secret}
	if p.Kind == googleDrive {
		cfg.AuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
		cfg.TokenURL = "https://oauth2.googleapis.com/token"
		cfg.Scope = googleAppScope
	} else {
		cfg.AuthURL = "https://login.microsoftonline.com/common/oauth2/v2.0/authorize"
		cfg.TokenURL = "https://login.microsoftonline.com/common/oauth2/v2.0/token"
		cfg.Scope = "https://graph.microsoft.com/Files.ReadWrite.AppFolder offline_access"
	}
	return cfg
}
func (cfg driveOAuthConfig) token(ctx context.Context, client *http.Client, form url.Values) (driveToken, error) {
	var empty driveToken
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	res, err := backupRequest(ctx, client, "POST", cfg.TokenURL, strings.NewReader(form.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}})
	if err != nil {
		return empty, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return empty, fmt.Errorf("OAuth HTTP %d", res.StatusCode)
	}
	var wire struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Type    string `json:"token_type"`
		Seconds int64  `json:"expires_in"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&wire); err != nil {
		return empty, err
	}
	if wire.Access == "" || !strings.EqualFold(wire.Type, "Bearer") || wire.Seconds <= 0 {
		return empty, errors.New("无效的授权响应")
	}
	return driveToken{wire.Access, wire.Refresh, time.Now().Add(time.Duration(wire.Seconds) * time.Second)}, nil
}
func openAuthorizationURL(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// Only the local browser callback uses this listener. Tokens are exchanged through the configured proxy.
func driveAuthorize(ctx context.Context, kind string, cfg driveOAuthConfig, client *http.Client, open func(string) error) (driveToken, error) {
	var empty driveToken
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return empty, err
	}
	host := listener.Addr().String()
	if kind == oneDrive {
		host = fmt.Sprintf("localhost:%d", listener.Addr().(*net.TCPAddr).Port)
	}
	redirect := "http://" + host + "/"
	state := rand.Text()
	var random [32]byte
	rand.Read(random[:])
	verifier := base64.RawURLEncoding.EncodeToString(random[:])
	hash := sha256.Sum256([]byte(verifier))
	type reply struct {
		code   string
		denied bool
	}
	done := make(chan reply, 1)
	server := http.Server{ReadHeaderTimeout: 4 * time.Second, MaxHeaderBytes: 8192, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.Host != host || r.URL.Path != "/" || q.Get("state") != state {
			http.Error(w, "Invalid callback", 400)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		res := reply{q.Get("code"), q.Get("error") != ""}
		if !res.denied && res.code == "" {
			http.Error(w, "Missing authorization code", 400)
			return
		}
		select {
		case done <- res:
		default:
		}
		io.WriteString(w, "Return to SshSail to continue. You can close this window.")
	})}
	go server.Serve(listener)
	defer server.Close()
	query := url.Values{"client_id": {cfg.ClientID}, "response_type": {"code"}, "redirect_uri": {redirect}, "scope": {cfg.Scope}, "state": {state}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}}
	if kind == googleDrive {
		query.Set("access_type", "offline")
		query.Set("prompt", "consent")
	}
	if err = open(cfg.AuthURL + "?" + query.Encode()); err != nil {
		return empty, err
	}
	select {
	case <-ctx.Done():
		return empty, ctx.Err()
	case r := <-done:
		if r.denied {
			return empty, errors.New("已取消授权")
		}
		token, err := cfg.token(ctx, client, url.Values{"grant_type": {"authorization_code"}, "code": {r.code}, "redirect_uri": {redirect}, "code_verifier": {verifier}})
		if err != nil {
			return empty, err
		}
		if token.RefreshToken == "" {
			return empty, errors.New("未取得离线授权，请重新授权")
		}
		return token, nil
	}
}

var driveTokenMu sync.Mutex

func driveAccess(ctx context.Context, p syncPrefs, credential string, client *http.Client) (string, error) {
	driveTokenMu.Lock()
	defer driveTokenMu.Unlock()
	if p.KeyRef != "" {
		var err error
		credential, err = keyring.Get(credentialsService, p.KeyRef)
		if err != nil {
			return "", err
		}
	}
	var auth driveLogin
	if credential == "" || json.Unmarshal([]byte(credential), &auth) != nil || auth.Token.RefreshToken == "" {
		return "", errors.New("请先授权云盘账号")
	}
	if auth.Token.AccessToken != "" && time.Now().Add(time.Minute).Before(auth.Token.Expiry) {
		return auth.Token.AccessToken, nil
	}
	cfg := p.driveOAuth(auth.Secret)
	token, err := cfg.token(ctx, client, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {auth.Token.RefreshToken}})
	if err != nil {
		return "", err
	}
	if token.RefreshToken == "" {
		token.RefreshToken = auth.Token.RefreshToken
	}
	auth.Token = token
	if p.KeyRef != "" {
		b, err := json.Marshal(auth)
		if err != nil {
			return "", err
		}
		if err = keyring.Set(credentialsService, p.KeyRef, string(b)); err != nil {
			return "", err
		}
	}
	return token.AccessToken, nil
}

func authorizeDrive(ctx context.Context, p syncPrefs, secret string) (string, string, error) {
	client, err := p.httpClient(45 * time.Second)
	if err != nil {
		return "", "", err
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	if p.Kind == googleDrive && secret == "" {
		return "", "", errors.New("请输入OAuth客户端密钥")
	}
	token, err := driveAuthorize(ctx, p.Kind, p.driveOAuth(secret), client, openAuthorizationURL)
	if err != nil {
		return "", "", err
	}
	api := driveAPI{kind: p.Kind, client: client, token: token.AccessToken}
	account, err := api.account(ctx)
	if err != nil {
		return "", "", err
	}
	raw, err := json.Marshal(driveLogin{secret, token})
	return string(raw), account, err
}
