package rdp

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"unicode/utf16"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/tpkt"
)

// The client copies its options, so a prompted password must be stored in the
// client's copy; otherwise TLS-only servers such as xrdp get no password and
// show their own login screen.
func TestPromptedPasswordReachesClientInfo(t *testing.T) {
	const prompted = "test-rdp-password"
	o := DefaultOptions()
	o.Host, o.Username = "rdp.example.invalid", "test-user"
	asked := 0
	o.AskPassword = func() (string, error) { asked++; return prompted, nil }
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	c.tpktConn = tpkt.NewConn(local, slog.New(slog.DiscardHandler))
	c.userChannelID, c.ioChannelID = 1007, 1003
	sent := make(chan []byte, 1)
	go func() {
		var wire bytes.Buffer
		_, _ = io.Copy(&wire, remote)
		sent <- wire.Bytes()
	}()
	if err := c.sendClientInfo(); err != nil {
		t.Fatal(err)
	}
	if err := c.credentials(); err != nil || asked != 1 || c.opts.Password != prompted {
		t.Fatalf("prompted password was not retained (asked %d times): %v", asked, err)
	}
	local.Close()
	var password bytes.Buffer
	for _, unit := range utf16.Encode([]rune(prompted)) {
		password.Write([]byte{byte(unit), byte(unit >> 8)})
	}
	if wire := <-sent; !bytes.Contains(wire, password.Bytes()) {
		t.Fatal("Client Info omitted the prompted password")
	}
	if o.Password != "" {
		t.Fatal("the caller's options were modified")
	}
}

func TestEmptyPromptedPasswordIsReused(t *testing.T) {
	o := DefaultOptions()
	o.Host = "rdp.example.invalid"
	asked := 0
	o.AskPassword = func() (string, error) { asked++; return "", nil }
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := c.credentials(); err != nil {
			t.Fatal(err)
		}
	}
	if asked != 1 {
		t.Fatalf("empty password prompted %d times, want 1", asked)
	}
}

func TestPasswordPromptFailureStopsCredSSPRetries(t *testing.T) {
	o := DefaultOptions()
	o.Host = "rdp.example.invalid"
	cancel := errors.New("prompt cancelled")
	o.AskPassword = func() (string, error) { return "", cancel }
	c, err := NewClient(o)
	if err != nil {
		t.Fatal(err)
	}
	err = c.authenticate(0, 0)
	if !errors.Is(err, cancel) || canRetryCredSSP(err) {
		t.Fatalf("prompt failure %v would retry CredSSP", err)
	}
}
