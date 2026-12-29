//go:build darwin && !ios

package hostmonitor

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

func init() { Local = localMac }

func localMac(parent context.Context, q query, publish func(Snapshot)) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil || total == 0 {
		return ErrUnsupported
	}
	boot, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return err
	}
	start := time.Unix(boot.Unix())
	var (
		hostSelf      func() uint32
		hostVM        func(uint32, int32, *uint32, *uint32) int32
		processorInfo func(uint32, int32, *uint32, **uint32, *uint32) int32
		releaseVM     func(uint32, *uint32, uint64) int32
		releasePort   func(uint32, uint32) int32
		getloadavg    func(*float64, int32) int32
		copyWord      func(*uint32, uintptr, uintptr) uintptr
	)
	for name, fn := range map[string]any{
		"mach_host_self": &hostSelf, "host_statistics64": &hostVM, "host_processor_info": &processorInfo,
		"mach_vm_deallocate": &releaseVM, "mach_port_deallocate": &releasePort,
		"getloadavg": &getloadavg, "memcpy": &copyWord,
	} {
		addr, e := purego.Dlsym(purego.RTLD_DEFAULT, name)
		if e != nil {
			return e
		}
		purego.RegisterFunc(fn, addr)
	}
	taskAddr, err := purego.Dlsym(purego.RTLD_DEFAULT, "mach_task_self_")
	if err != nil {
		return err
	}
	var task uint32
	copyWord(&task, taskAddr, 4)
	host := hostSelf()
	defer releasePort(task, host)
	var diskIO func() map[string]counts
	if q.page == Overview {
		var closeLib func()
		diskIO, closeLib = macDiskReader()
		if closeLib != nil {
			defer closeLib()
		}
	}
	err = poll(ctx, cancel, q, publish, func(request string) (sample, error) {
		s := sample{mac: true, mounts: map[string]string{"/": "root"}}
		// Only collect inventories on request. No resident shell for local stats.
		if strings.ContainsAny(request, "wdupin") {
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", macScript, "sh", request)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			out, e := cmd.StdoutPipe()
			if e != nil {
				return s, e
			}
			if e = cmd.Start(); e != nil {
				return s, e
			}
			s, e = newReader(out).macSample()
			_ = out.Close()
			waitErr := cmd.Wait()
			if e != nil {
				return s, e
			}
			if waitErr != nil {
				return s, waitErr
			}
		}
		s.Uptime = time.Since(start).Seconds()
		// HOST_VM_INFO64, in 32-bit words. Free already includes speculative pages.
		var vm [64]uint32
		n := uint32(len(vm))
		if hostVM(host, 4, &vm[0], &n) != 0 || n < 4 {
			return s, ErrUnsupported
		}
		s.Memory = Memory{Total: total, Available: min(total, (uint64(vm[0])+uint64(vm[2]))*uint64(os.Getpagesize()))}
		var cores, words uint32
		var ticks *uint32
		// PROCESSOR_CPU_LOAD_INFO returns Mach-owned user/system/idle/nice ticks.
		if processorInfo(host, 2, &cores, &ticks, &words) != 0 || ticks == nil {
			return s, ErrUnsupported
		}
		defer releaseVM(task, ticks, uint64(words)*4)
		if cores == 0 || cores > maxRows || words != 4*cores {
			return s, errInvalidSample
		}
		s.cpu = macCPU(unsafe.Slice(ticks, words))
		if q.page != Processes {
			s.net = macInterfaces()
		}
		if q.page == Overview {
			var load [3]float64
			if getloadavg(&load[0], 3) == 3 {
				for i, v := range load {
					s.Load[i] = strconv.FormatFloat(v, 'f', 2, 64)
				}
			}
			if diskIO != nil {
				s.io = diskIO()
			}
		}
		return s, nil
	})
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func macInterfaces() map[string]counts {
	data, err := syscall.RouteRIB(unix.NET_RT_IFLIST2, 0)
	if err != nil {
		return nil
	}
	out := map[string]counts{}
	for len(data) >= 4 {
		size := int(binary.NativeEndian.Uint16(data))
		if size < 4 || size > len(data) {
			break
		}
		msg := data[:size]
		data = data[size:]
		if msg[3] != unix.RTM_IFINFO2 || size < unix.SizeofIfMsghdr2+8 {
			continue
		}
		var hdr unix.IfMsghdr2
		copy(unsafe.Slice((*byte)(unsafe.Pointer(&hdr)), unix.SizeofIfMsghdr2), msg)
		if hdr.Flags&unix.IFF_UP == 0 || hdr.Flags&unix.IFF_LOOPBACK != 0 {
			continue
		}
		addr := msg[unix.SizeofIfMsghdr2:]
		n := int(addr[5])
		if n > 0 && n <= len(addr)-8 {
			out[string(addr[8:8+n])] = counts{hdr.Data.Ibytes, hdr.Data.Obytes}
		}
	}
	return out
}

// Avoid spawning ioreg on every local refresh. Multiple storage drivers
// cannot be attributed to the root volume by their enumeration order.
func macDiskReader() (func() map[string]counts, func()) {
	lib, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil, nil
	}
	closeLib := func() { _ = purego.Dlclose(lib) }
	var (
		matching   func(string) uintptr
		services   func(uint32, uintptr, *uint32) int32
		next       func(uint32) uint32
		release    func(uint32) int32
		property   func(uint32, uintptr, uintptr, uint32) uintptr
		makeString func(uintptr, string, uint32) uintptr
		get        func(uintptr, uintptr) uintptr
		getNumber  func(uintptr, int32, *uint64) bool
		free       func(uintptr)
	)
	for name, fn := range map[string]any{
		"IOServiceMatching": &matching, "IOServiceGetMatchingServices": &services,
		"IOIteratorNext": &next, "IOObjectRelease": &release, "IORegistryEntryCreateCFProperty": &property,
		"CFStringCreateWithCString": &makeString, "CFDictionaryGetValue": &get, "CFNumberGetValue": &getNumber, "CFRelease": &free,
	} {
		addr, e := purego.Dlsym(lib, name)
		if e != nil {
			closeLib()
			return nil, nil
		}
		purego.RegisterFunc(fn, addr)
	}
	return func() map[string]counts {
		var it uint32
		match := matching("IOBlockStorageDriver")
		if match == 0 || services(0, match, &it) != 0 {
			return nil
		}
		defer release(it)
		disk := next(it)
		if disk == 0 {
			return nil
		}
		defer release(disk)
		if second := next(it); second != 0 {
			release(second)
			return nil
		}
		key := makeString(0, "Statistics", 0x08000100)
		if key == 0 {
			return nil
		}
		defer free(key)
		stats := property(disk, key, 0, 0)
		if stats == 0 {
			return nil
		}
		defer free(stats)
		var pair counts
		for name, dst := range map[string]*uint64{"Bytes (Read)": &pair.first, "Bytes (Write)": &pair.second} {
			k := makeString(0, name, 0x08000100)
			if k == 0 {
				return nil
			}
			v := get(stats, k)
			free(k)
			if v == 0 || !getNumber(v, 4, dst) {
				return nil
			}
		}
		return map[string]counts{"root": pair}
	}, closeLib
}
