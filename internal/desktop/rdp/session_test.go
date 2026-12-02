package rdp

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/zatxm/sshsail/internal/desktop"
)

func TestCancelHandshake(t *testing.T) {
	for _, stage := range []string{"dial", "negotiation"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			entered := make(chan struct{})
			var blocked net.Conn
			dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
				if stage == "dial" {
					close(entered)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				local, peer := net.Pipe()
				blocked = peer
				close(entered)
				return local, nil
			}
			result := make(chan error, 1)
			go func() {
				_, err := Open(ctx, dial, "localhost:3389", desktop.Options{Username: "fixture", Password: "fixture"})
				result <- err
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("handshake never dialed")
			}
			if blocked != nil {
				defer blocked.Close()
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancellation left the connection open")
			}
		})
	}
}
func TestPCKeyboardCodes(t *testing.T) {
	for _, pair := range []struct {
		r     rune
		code  uint16
		shift bool
	}{
		{'a', 30, false}, {'Z', 44, true}, {'?', 53, true}, {'|', 43, true}, {'~', 41, true}, {'9', 10, false}, {' ', 57, false},
	} {
		got, ok := runeCode(pair.r)
		if !ok || got.code != pair.code || got.shift != pair.shift {
			t.Errorf("%q maps to %+v", pair.r, got)
		}
	}
	for key, want := range map[desktop.Key]uint16{desktop.KeyF10: 68, desktop.KeyF11: 87, desktop.KeyF12: 88, desktop.KeyDown: 0xe050} {
		if got := keyCode(key); got != want {
			t.Errorf("key %d = %#x, want %#x", key, got, want)
		}
	}
	if _, ok := runeCode('船'); ok {
		t.Fatal("Unicode text mapped to physical key")
	}
}
