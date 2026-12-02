package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestDesktopTaskPermissions(t *testing.T) {
	if len(actionSpecs(mcpPrefs{})) != 0 {
		t.Fatal("actions enabled by default")
	}
	p := mcpPrefs{RemoteJobs: true, WriteText: true, Reports: true}
	if len(actionSpecs(p)) != 0 {
		t.Fatal("remote tools need a shared host")
	}
	p.Hosts = []string{"test"}
	if len(actionSpecs(p)) != 5 || (&terminalJob{}).shared(p) || !(&terminalJob{hostID: "test"}).shared(p) {
		t.Fatal("remote access must not grant local access")
	}
	for _, s := range []string{"../other", "/foo/bar/../x", "/other/x", "x\ny", "x\u202ey"} {
		if _, err := draftPath("/foo", s); err == nil {
			t.Fatalf("invalid destination %q", s)
		}
	}
}
func TestJobOutputOffsets(t *testing.T) {
	j := &terminalJob{state: "running"}
	raw := bytes.Repeat([]byte("汉字"), 60000)
	for i := 0; i < len(raw); i += 701 {
		_, _ = j.Write(raw[i:min(i+701, len(raw))])
	}
	var offset int64
	var got strings.Builder
	for offset < int64(len(raw)) {
		v, err := j.poll(offset, 203)
		if err != nil {
			t.Fatal(err)
		}
		if offset == 0 && v["skipped_bytes"].(int64) < int64(len(raw)-jobOutputLimit) {
			t.Fatal("overflow not reported")
		}
		next := v["next_offset"].(int64)
		if next <= offset {
			t.Fatal("cursor stalled")
		}
		got.WriteString(v["output"].(string))
		offset = next
	}
	if !bytes.HasSuffix(raw, []byte(got.String())) || got.Len() < jobOutputLimit-3 {
		t.Fatal("content or UTF-8 boundary lost")
	}
	j.Write([]byte{0xe4})
	v, _ := j.poll(offset, 4)
	if v["next_offset"] != offset {
		t.Fatal("incomplete UTF-8 rune emitted")
	}
	j.Write([]byte{0xb8, 0xad})
	v, _ = j.poll(offset, 4)
	if v["output"] != "中" {
		t.Fatal(v)
	}
}
func TestJobCancellationAndExpiry(t *testing.T) {
	target := jobTarget{session: "one", run: func(ctx context.Context, _ string, w io.Writer) (int, error) {
		io.WriteString(w, "ok")
		<-ctx.Done()
		return -1, ctx.Err()
	}}
	m := &mcpService{}
	j, err := m.startJob(t.Context(), target, "build")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.startJob(t.Context(), target, "again"); err == nil {
		t.Fatal("second active job accepted")
	}
	j.stop()
	for deadline := time.Now().Add(2 * time.Second); ; {
		v, _ := j.poll(0, 4)
		if v["state"] == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(v)
		}
		time.Sleep(time.Millisecond)
	}
	j.mu.Lock()
	j.ended = time.Now().Add(-11 * time.Minute)
	j.mu.Unlock()
	m.pruneJobs()
	if len(m.jobs) != 0 {
		t.Fatal("expired job still available")
	}
}
