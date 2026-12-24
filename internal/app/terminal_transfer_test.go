package app

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/sshsail/internal/term"
	"github.com/zatxm/sshsail/internal/termtransfer"
)

func TestTerminalTransferInput(t *testing.T) {
	link := &completionTestLink{}
	done := make(chan func(), 1)
	tt := &terminalTab{screen: term.New(80, 24, 0), link: link}
	tt.transfer = &termtransfer.Filter{
		Send: link.send, Post: func(fn func()) bool { done <- fn; return true },
		Choose: func(ctx context.Context, r termtransfer.Request) (termtransfer.Selection, error) {
			<-ctx.Done()
			return termtransfer.Selection{}, ctx.Err()
		},
		Notify: func(s termtransfer.Status) {
			if !s.Done || s.Protocol != "XMODEM" || s.Filename != "file" || !s.Upload {
				t.Error(s)
			}
		},
	}
	defer tt.transfer.Close()
	tt.screen.Write([]byte("host$ "))
	tt.send([]byte("rx file"))
	tt.screen.Write([]byte("rx file"))
	tt.send([]byte("\r"))
	if !tt.transfer.Active() || tt.send([]byte("must not send")) || tt.canSendSnippet() {
		t.Fatal("transfer did not take exclusive control of terminal input")
	}
	tt.handle(fego.Event{Kind: fego.KeyDown, Control: true, Key: "C"})
	select {
	case fn := <-done:
		fn()
	case <-time.After(time.Second):
		t.Fatal("Ctrl+C did not cancel")
	}
	if tt.transfer.Active() || !tt.send([]byte("pwd\r")) || !bytes.Contains(link.Bytes(), []byte("pwd\r")) {
		t.Fatal("input did not resume after cancellation")
	}
}
