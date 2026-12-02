package sftpclient

import (
	"math"
	"testing"
)

func TestUploadPercent(t *testing.T) {
	for _, tc := range []struct {
		state                TransferState
		done, total, resumed int64
		want                 int
	}{
		{TransferQueued, 0, 0, 0, -1}, {TransferRunning, 0, 150, 0, 0},
		{TransferRunning, 55, 100, 20, 55}, {TransferPaused, 33, 66, 12, 50},
		{TransferRunning, math.MaxInt64 / 2, math.MaxInt64, 0, 49},
		{TransferFailed, 100, 100, 0, 99}, {TransferRunning, 100, 100, 0, 99},
		{TransferCompleted, 0, 0, 0, 100},
	} {
		snap := TransferSnapshot{Operation: OperationUpload, State: tc.state, BytesDone: tc.done, BytesTotal: tc.total, Resumed: tc.resumed}
		pct, ok := snap.UploadPercent()
		if ok != (tc.want >= 0) || ok && pct != tc.want {
			t.Fatalf("%+v: %d %v", tc, pct, ok)
		}
	}
}

func BenchmarkUploadPercent(b *testing.B) {
	s := TransferSnapshot{Operation: OperationUpload, State: TransferRunning, BytesDone: 1 << 32, BytesTotal: 1 << 34}
	b.ReportAllocs()
	for b.Loop() {
		pct, known := s.UploadPercent()
		if !known || pct != 25 {
			b.Fatal(pct)
		}
	}
}
