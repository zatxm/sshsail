package mobile

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func releaseImagePages() {
	if runtime.GOOS != "android" {
		return
	}
	f, err := os.Open("/proc/self/smaps")
	if err != nil {
		return
	}
	defer f.Close()
	cleanImageRanges(f, func(addr, size uintptr) {
		// Avoid reading a whole cluster back for a single hot function.
		if _, _, err := unix.Syscall(unix.SYS_MADVISE, addr, size, unix.MADV_RANDOM); err == 0 {
			unix.Syscall(unix.SYS_MADVISE, addr, size, unix.MADV_DONTNEED)
		}
	})
}

func cleanImageRanges(r io.Reader, release func(uintptr, uintptr)) {
	var addr, size uintptr
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Bytes()
		if addr != 0 && bytes.HasPrefix(line, []byte("Anonymous:")) {
			// Read-only mappings can still contain the loader's private relocations.
			if bytes.Equal(bytes.TrimSpace(line[len("Anonymous:"):]), []byte("0 kB")) {
				release(addr, size)
			}
			addr = 0
			continue
		}
		if bytes.IndexByte(line, '-') < 0 {
			continue
		}
		addr = 0
		if !bytes.HasSuffix(line, []byte("/libfego.so")) {
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) != 6 || fields[4] == "0" || !strings.HasPrefix(fields[5], "/data/app/") ||
			(fields[1] != "r-xp" && fields[1] != "r--p") {
			continue
		}
		first, last, _ := strings.Cut(fields[0], "-")
		lo, e1 := strconv.ParseUint(first, 16, strconv.IntSize)
		hi, e2 := strconv.ParseUint(last, 16, strconv.IntSize)
		if e1 == nil && e2 == nil && lo > 0 && hi > lo {
			addr, size = uintptr(lo), uintptr(hi-lo)
		}
	}
}
