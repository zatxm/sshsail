package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWindowsPTYLaunchesExecutableFromPATH(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, cliLaunchKey{}, &cliLaunch{Args: []string{"cmd", "/d", "/c", "echo", "sshsail-path-ok"}})
	link, err := openLine(ctx, nil, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer link.close()
	var output strings.Builder
	err = link.read(func(chunk []byte) bool {
		output.Write(chunk)
		return true
	})
	if err != nil || !strings.Contains(output.String(), "sshsail-path-ok") {
		t.Fatalf("shell output %q, error %v", output.String(), err)
	}
}
