package httpclient

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func ParseURL(raw string, remoteHTTP bool) (*url.URL, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("请输入有效的服务地址")
	}
	for key := range u.Query() {
		switch strings.ToLower(key) {
		case "api-key", "api_key", "apikey", "access_token", "token", "key", "password":
			return nil, errors.New("请在密钥字段中填写凭据")
		}
	}
	if u.Scheme == "https" {
		return u, nil
	}
	if u.Scheme == "http" && (remoteHTTP || u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
		return u, nil
	}
	return nil, errors.New("远程服务需要HTTPS，本机服务可使用HTTP")
}

// New returns a client that leaves redirects to the caller.
func New(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// RedactError removes request URLs from transport errors.
func RedactError(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}
