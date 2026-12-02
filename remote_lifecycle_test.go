package main

import (
	"context"
	"image"
	"testing"

	ds "github.com/zatxm/sshsail/internal/desktop"
)

type releaseInputSession struct {
	ds.Session
	key     ds.KeyEvent
	pointer image.Point
	buttons ds.Buttons
}

func (s *releaseInputSession) SendKey(key ds.KeyEvent) error {
	s.key = key
	return nil
}

func (s *releaseInputSession) SendPointer(x, y int, buttons ds.Buttons) error {
	s.pointer, s.buttons = image.Pt(x, y), buttons
	return nil
}

func TestRemoteCloseReleasesDisplayAndDeliversHeldInput(t *testing.T) {
	session := &releaseInputSession{buttons: ds.ButtonLeft}
	tab := &tab{visible: true}
	a := &workspace{visibleRemote: tab}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &remoteTab{
		a: a, tab: tab, ctx: ctx, cancel: cancel, session: session, live: true,
		held: map[string]ds.KeyEvent{"Shift": {Key: ds.KeyShift, Down: true}},
		pos:  image.Pt(42, 51), buttons: ds.ButtonLeft, input: make(chan func(ds.Session) error, 10),
	}
	r.close()
	if r.session != nil || a.visibleRemote != nil || tab.visible || r.live {
		t.Fatal("closed tab still references the session or visible desktop")
	}
	if ctx.Err() != nil || len(r.input) != 3 {
		t.Fatal("transport must stay open until the key and mouse releases are delivered")
	}
	for len(r.input) > 0 {
		if err := (<-r.input)(session); err != nil {
			t.Fatal(err)
		}
	}
	if ctx.Err() == nil || session.key != (ds.KeyEvent{Key: ds.KeyShift}) || session.pointer != r.pos || session.buttons != 0 {
		t.Fatalf("close did not release held input: key=%+v pointer=%v buttons=%v", session.key, session.pointer, session.buttons)
	}
}

func TestClosingInactiveRemoteKeepsVisibleDesktop(t *testing.T) {
	current := &tab{visible: true}
	a := &workspace{visibleRemote: current}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &remoteTab{a: a, tab: &tab{}, ctx: ctx, cancel: cancel, session: &releaseInputSession{}}
	r.close()
	r.activate(true)
	if a.visibleRemote != current || !current.visible || r.live || r.session != nil || ctx.Err() == nil {
		t.Fatal("closing a background tab must affect only its own desktop")
	}
}
