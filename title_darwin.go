package main

import (
	"github.com/aymanbagabas/go-pty"
	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
	"sync"
	"unsafe"
)

func localShellOptions(args, env []string) ([]string, []string) { return args, env }
func nativeTitleState(pt pty.Pty, pid int) func() (string, []string) {
	return unixTitleState(pt.(pty.UnixPty).Master(), pid)
}

// PROC_PIDVNODEPATHINFO returns the cwd and root vnode_info_path records.
// Each path is the final MAXPATHLEN bytes of its equally sized record.
var pidInfo = sync.OnceValue(func() func(int32, int32, uint64, unsafe.Pointer, int32) int32 {
	h, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_LAZY)
	if err != nil {
		return nil
	}
	var info func(int32, int32, uint64, unsafe.Pointer, int32) int32
	purego.RegisterLibFunc(&info, h, "proc_pidinfo")
	return info
})

func processDirectory(pid int) string {
	info := pidInfo()
	if info == nil {
		return ""
	}
	var buf [4096]byte
	n := int(info(int32(pid), 9, 0, unsafe.Pointer(&buf[0]), int32(len(buf))))
	if n < 2*unix.PathMax || n > len(buf) {
		return ""
	}
	return unix.ByteSliceToString(buf[n/2-unix.PathMax : n/2])
}
