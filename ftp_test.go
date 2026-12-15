package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/sftpclient"
)

func ftpTestHost(t *testing.T) (context.Context, Profile, string) {
	t.Helper()
	if err := exec.Command("python3", "-c", "from pyftpdlib.servers import FTPServer").Run(); err != nil {
		t.Skip("requires pyftpdlib for a loopback server")
	}
	root := t.TempDir()
	fixture := `
import sys
from pyftpdlib.authorizers import DummyAuthorizer
from pyftpdlib.handlers import FTPHandler
from pyftpdlib.servers import FTPServer
a=DummyAuthorizer()
a.add_user("test","test-only",sys.argv[1],perm="elradfmwMT")
a.add_anonymous(sys.argv[1])
FTPHandler.authorizer=a
s=FTPServer(("127.0.0.1",0),FTPHandler)
print(s.socket.getsockname()[1],flush=True)
s.serve_forever()
`
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "python3", "-c", fixture, root)
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { cancel(); cmd.Wait() })
	line, e := bufio.NewReader(stdout).ReadString('\n')
	if e != nil {
		t.Fatal(e)
	}
	port, e := strconv.Atoi(strings.TrimSpace(line))
	if e != nil {
		t.Fatal(e)
	}
	p := Profile{Name: "Files", Protocol: "FTP", Address: "127.0.0.1", Port: port, User: "test", trialPassword: "test-only"}
	return ctx, p, root
}

func TestFTPHostAndFileQueue(t *testing.T) {
	ctx, p, root := ftpTestHost(t)
	if e := p.validate(); e != nil || !p.supportsFiles() || ports["FTP"] != 21 {
		t.Fatal("invalid FTP host", e)
	}
	if got, err := testConnection(ctx, p, "zh-CN"); got != "FTP目录访问成功" || err != nil {
		t.Fatal(got, err)
	}
	bad := p
	bad.trialPassword = "wrong"
	if _, err := testConnection(ctx, bad, "zh-CN"); err == nil || !strings.Contains(err.Error(), "失败") {
		t.Fatal("incorrect password accepted")
	}
	anon := p
	anon.User = ""
	anon.trialPassword = ""
	if got, err := testConnection(ctx, anon, "zh-CN"); got != "FTP目录访问成功" || err != nil {
		t.Fatal(got, err)
	}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return openFTP(ctx, p, true) }, nil)
	defer worker.Close()
	result := func() error {
		t.Helper()
		select {
		case r := <-worker.Results():
			return r.Err
		case <-ctx.Done():
			t.Fatal("FTP operation timed out")
			return ctx.Err()
		}
	}
	src := t.TempDir()
	payload := bytes.Repeat([]byte{0, 1, 9, 255, 10}, 123456)
	if e := os.WriteFile(filepath.Join(src, "两个 words.bin"), payload, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(src, "empty"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	if _, ok := worker.QueueUpload(src, "/uploaded", true, sftpclient.ExistingFail); !ok {
		t.Fatal("queue refused upload")
	}
	if e := result(); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(filepath.Join(root, "uploaded", "两个 words.bin")); e != nil || !bytes.Equal(b, payload) {
		t.Fatal("remote upload mismatch", e)
	}
	dst := filepath.Join(t.TempDir(), "down")
	worker.QueueDownload("/uploaded", dst, true, sftpclient.ExistingFail)
	if e := result(); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(filepath.Join(dst, "两个 words.bin")); e != nil || !bytes.Equal(b, payload) {
		t.Fatal("download mismatch", e)
	}
	worker.QueueUpload(filepath.Join(src, "empty"), "/uploaded/两个 words.bin", false, sftpclient.ExistingFail)
	if !errors.Is(result(), sftpclient.ErrDestinationExists) {
		t.Fatal("existing destination was not protected")
	}
	worker.QueueUpload(filepath.Join(src, "empty"), "/uploaded/两个 words.bin", false, sftpclient.ExistingReplace)
	if e := result(); e != nil {
		t.Fatal(e)
	}
	r, e := openFTP(ctx, p, true)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	f, e := r.Open("/uploaded/两个 words.bin")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	b, e := io.ReadAll(f)
	if e != nil || len(b) != 0 {
		t.Fatal("replacement not committed", len(b), e)
	}
}
