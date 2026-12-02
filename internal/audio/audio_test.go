package audio

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

type testSpeaker struct {
	pcm     bytes.Buffer
	reject  error
	entered chan struct{}
	closed  int
}

func (s *testSpeaker) write(p []byte, cancel <-chan struct{}) (int, error) {
	if s.entered != nil {
		close(s.entered)
		<-cancel
		return 0, ErrClosed
	}
	if s.reject != nil {
		return 0, s.reject
	}
	// The device may consume fewer frames than the caller supplied.
	return s.pcm.Write(p[:min(4, len(p))])
}
func (s *testSpeaker) close() { s.closed++ }
func testOutput(d device) *Output {
	return &Output{format: Format{48000, 2}, device: d, stop: make(chan struct{})}
}
func TestPCMStream(t *testing.T) {
	for _, f := range []Format{{7999, 1}, {192001, 2}, {44100, 0}, {48000, 3}} {
		if _, err := Open(f); !errors.Is(err, ErrFormat) {
			t.Fatalf("format %+v: %v", f, err)
		}
	}
	dev := new(testSpeaker)
	o := testOutput(dev)
	if _, err := o.Write([]byte{0, 1}); err != ErrFrame {
		t.Fatalf("partial stereo frame: %v", err)
	}
	p := bytes.Repeat([]byte{3, 1, 7, 2}, 2100)
	if n, err := o.Write(p); err != nil || n != len(p) || !bytes.Equal(dev.pcm.Bytes(), p) {
		t.Fatalf("partial device writes: %d %v", n, err)
	}
	dev.reject = errors.New("unavailable")
	if _, err := o.Write(p); err != dev.reject {
		t.Fatal(err)
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	o.Close()
	if _, err := o.Write(nil); err != ErrClosed || dev.closed != 1 {
		t.Fatal("closed device accepted a write or was released twice")
	}
}
func TestInterruptPCMWrite(t *testing.T) {
	dev := &testSpeaker{entered: make(chan struct{})}
	o := testOutput(dev)
	result := make(chan error, 1)
	go func() { _, e := o.Write(make([]byte, 32)); result <- e }()
	<-dev.entered
	go o.Close()
	select {
	case e := <-result:
		if e != ErrClosed {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("device blocked close")
	}
	o.Close()
}
