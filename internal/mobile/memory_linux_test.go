package mobile

import (
	"strings"
	"testing"
)

func TestCleanImageRanges(t *testing.T) {
	const maps = `1000-3000 r-xp 0 00:01 42 /data/app/test/lib/arm64/libfego.so
Size: 8 kB
Anonymous: 0 kB
3000-4000 r--p 0 00:01 42 /data/app/test/lib/arm64/libfego.so
Anonymous: 4 kB
4000-5000 rw-p 0 00:01 42 /data/app/test/lib/arm64/libfego.so
Anonymous: 0 kB
5000-6000 r--p 0 00:01 42 /data/app/test/lib/arm64/libfego.so
6000-7000 r-xp 0 00:01 53 /system/lib64/libart.so
Anonymous: 0 kB
7000-8000 r--p 0 00:01 42 /data/app/test/lib/arm64/libfego.so
Anonymous: 0 kB
`
	var got [][2]uintptr
	cleanImageRanges(strings.NewReader(maps), func(addr, size uintptr) {
		got = append(got, [2]uintptr{addr, size})
	})
	if len(got) != 2 || got[0] != [2]uintptr{0x1000, 0x2000} || got[1] != [2]uintptr{0x7000, 0x1000} {
		t.Fatalf("unexpected discard ranges: %x", got)
	}
}
