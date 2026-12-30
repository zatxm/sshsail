//go:build android

package main

import (
	"context"
	"errors"
	"os"
	"runtime/debug"
	"sync"

	"github.com/zatxm/sshsail/internal/mobile"
)

var picking sync.Mutex
var result = make(chan document, 1)

type document struct {
	fd   int
	name string
}

func chosen(fd int, name string) { result <- document{fd, name} }
func pick(name string) (*os.File, error) {
	if !picking.TryLock() {
		return nil, errors.New("已有文件选择窗口")
	}
	defer picking.Unlock()
	choose(name)
	d := <-result
	if d.fd == -1 {
		return nil, context.Canceled
	}
	if d.fd < 0 {
		return nil, errors.New("无法打开文件")
	}
	return os.NewFile(uintptr(d.fd), d.name), nil
}

func main() {
	// Leave room for Android's runtime, native libraries and display buffers.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(48 << 20)
	}
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(80)
	}
	dir, key := device()
	mobile.Run(dir, key, pick, browse, install, sessionService)
}
