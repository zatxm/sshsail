package app

import (
	"context"

	"errors"
	"fmt"
	"io"
	"os"

	"strings"

	"github.com/pkg/sftp"
	"github.com/zatxm/sshsail/internal/scpclient"
	"github.com/zatxm/sshsail/internal/sftpclient"
	"golang.org/x/crypto/ssh"
)

// OpenSSH handles agent, key and password prompts for managed connections.
// Askpass runs in its own process; passwords never enter the saved profile.
func askpass() int {
	if len(os.Args) != 2 {
		return 1
	}
	prompt := os.Args[1]
	kind := "password"
	if strings.Contains(strings.ToLower(prompt), "passphrase for key") {
		kind = "passphrase"
	}
	if os.Getenv("SSH_ASKPASS_PROMPT") == "confirm" || strings.Contains(prompt, "(yes/no") {
		kind = "confirm"
	} else if os.Getenv("SSH_ASKPASS_PROMPT") == "none" {
		kind = "info"
	}
	if os.Getenv("SSHSAIL_ASKPASS_CONFIRM_ONLY") == "1" && kind != "confirm" {
		return 1
	}
	ctx := context.WithValue(context.Background(), connectionLocale{}, os.Getenv("SSHSAIL_ASKPASS_LANG"))
	answer, err := systemPrompt(ctx, kind, "SshSail · SSH", prompt)
	if err != nil {
		return 1
	}
	fmt.Println(answer)
	return 0
}

var errSFTPUnavailable = errors.New("服务器拒绝SFTP子系统")

func openSFTPChannel(conn *ssh.Client) (*sftp.Client, error) {
	ch, requests, err := conn.OpenChannel("session", nil)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(requests)
	ok, err := ch.SendRequest("subsystem", true, ssh.Marshal(struct{ Name string }{"sftp"}))
	if err != nil || !ok {
		ch.Close()
		if err != nil {
			return nil, err
		}
		return nil, errSFTPUnavailable
	}
	go io.Copy(io.Discard, ch.Stderr())
	c, err := sftp.NewClientPipe(ch, ch)
	if err != nil {
		ch.Close()
	}
	return c, err
}

func openFileBrowserRemote(ctx context.Context, p Profile, shared *ssh.Client) (sftpclient.Remote, error) {
	return connectFileTransfer(ctx, p, shared, false)
}

func connectFileTransfer(ctx context.Context, p Profile, shared *ssh.Client, test bool) (sftpclient.Remote, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	if p.Protocol == "FTP" {
		return openFTP(ctx, p, test)
	}
	if p.nativeSSH() {
		release := func() {}
		if shared == nil {
			conn, _, err := nativeSSHConnect(ctx, p, false, test)
			if err != nil {
				return nil, err
			}
			shared = conn.Client()
			stop := context.AfterFunc(ctx, conn.Cancel)
			release = func() { stop(); conn.Cancel() }
		}
		if shared == nil {
			release()
			return nil, errors.New("SSH连接已关闭")
		}
		if (p.Protocol == "SSH" || p.Protocol == "Mosh") && p.Transfer == "scp" {
			return sftpclient.NewSCP(scpclient.SSH(shared), release), nil
		}
		client, err := openSFTPChannel(shared)
		if err != nil {
			if (p.Protocol == "SSH" || p.Protocol == "Mosh") && p.Transfer == "" && errors.Is(err, errSFTPUnavailable) {
				return sftpclient.NewSCP(scpclient.SSH(shared), release), nil
			}
			release()
			return nil, err
		}
		go func() { client.Wait(); release() }()
		return sftpclient.FromClient(client), nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	confirmTrust := test && canPromptSyncTrust(ctx)
	base, dir, err := connectionArgs(p, test && !confirmTrust)
	if err != nil {
		return nil, err
	}
	args := append(base, "-o", "ConnectTimeout=15", "-T", "-s", "--", p.Address, "sftp")
	cmd := backgroundSSH(ctx, args...)
	cmd.Dir = dir
	language, _ := ctx.Value(connectionLocale{}).(string)
	cmd.Env = append(os.Environ(), "SSHSAIL_ASKPASS_LANG="+language, "SSH_ASKPASS="+self, "SSH_ASKPASS_REQUIRE=force", "SSHSAIL_ASKPASS=1")
	if confirmTrust && !(p.manualSync && ctx.Value(sshSyncMethod{}) == "probe") {
		// Accept a first-use confirmation without enabling password prompts on scheduled jobs.
		cmd.Env = append(cmd.Env, "SSHSAIL_ASKPASS_CONFIRM_ONLY=1")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		out.Close()
		return nil, err
	}
	var diag strings.Builder
	cmd.Stderr = &boundedText{dst: &diag, left: 4096}
	if err = cmd.Start(); err != nil {
		out.Close()
		in.Close()
		return nil, err
	}
	client, err := sftp.NewClientPipe(out, in)
	if err != nil {
		in.Close()
		out.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if msg := strings.TrimSpace(diag.String()); msg != "" {
			return nil, fmt.Errorf("%s", msg)
		}
		return nil, err
	}
	go func() { _ = client.Wait(); in.Close(); out.Close(); _ = cmd.Wait() }()
	return sftpclient.FromClient(client), nil
}

// Keep just the first diagnostic from the SSH process.
type boundedText struct {
	dst  *strings.Builder
	left int
}

func (w *boundedText) Write(p []byte) (int, error) {
	n := min(len(p), w.left)
	w.dst.Write(p[:n])
	w.left -= n
	return len(p), nil
}
