package sshconn

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCommandLineLimitAcrossReadFragments(t *testing.T) {
	const limit = 64 << 10
	middle := strings.Repeat("a", limit-1) + "\n"
	long := strings.Repeat("b", limit)
	data := middle + long + "\nlast"
	var lengths []int
	stop, err := deliverLines(strings.NewReader(data), limit, true, func(line []byte) bool {
		lengths = append(lengths, len(line))
		return true
	})
	if err != nil || stop || !slices.Equal(lengths, []int{limit, 4}) {
		t.Fatalf("skip long line: %v stopped=%v error=%v", lengths, stop, err)
	}
	if _, err := deliverLines(strings.NewReader(data), limit, false, func([]byte) bool { return true }); !errors.Is(err, ErrCommandOutputTooLarge) {
		t.Fatalf("strict limit: %v", err)
	}
	stop, err = deliverLines(strings.NewReader(long), limit, false, func(p []byte) bool {
		if len(p) != limit {
			t.Fatalf("partial line has %d bytes", len(p))
		}
		return false
	})
	if !stop || err != nil {
		t.Fatalf("stop at EOF-sized line: %v, %v", stop, err)
	}
}
