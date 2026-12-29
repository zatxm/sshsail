package hostmonitor

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func init() { Local = localWindows }

var globalMemoryStatus = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func localWindows(parent context.Context, q query, publish func(Snapshot)) error {
	if err := parent.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	n := windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS)
	if n == 0 || n > maxRows {
		return ErrUnsupported
	}
	times := make([]processorTimes, n)
	var processBuf []byte
	var lastProcesses int
	var drive string
	var disk diskCounters
	if q.page == Overview {
		dir, err := windows.GetSystemWindowsDirectory()
		if err != nil {
			return err
		}
		drive = filepath.VolumeName(dir)
		disk.open(drive)
		defer disk.close()
	}
	var ioRate Transfer
	err := poll(ctx, cancel, q, func(s Snapshot) {
		if len(s.Disks) != 0 && s.Disks[0].SystemVolume {
			s.Disks[0].IO = ioRate
		}
		publish(s)
	}, func(request string) (sample, error) {
		s := sample{pageSize: 1} // SYSTEM_PROCESS_INFORMATION reports working sets in bytes.
		s.Uptime = windows.DurationSinceBoot().Seconds()
		var mem struct {
			length, load     uint32
			total, available uint64
			_                [5]uint64
		}
		mem.length = uint32(unsafe.Sizeof(mem))
		if ok, _, err := globalMemoryStatus.Call(uintptr(unsafe.Pointer(&mem))); ok == 0 {
			return s, err
		}
		s.Memory = Memory{Total: mem.total, Available: mem.available}
		const stride = uint32(unsafe.Sizeof(processorTimes{}))
		var size uint32
		if err := windows.NtQuerySystemInformation(windows.SystemProcessorPerformanceInformation, unsafe.Pointer(&times[0]), n*stride, &size); err != nil {
			return s, err
		}
		if size == 0 || size%stride != 0 || size > n*stride {
			return s, errInvalidSample
		}
		s.cpu = windowsCPU(times[:size/stride])
		if strings.Contains(request, "w") {
			s.System = windowsSystem()
		}
		if strings.Contains(request, "d") {
			s.Disks = windowsDisks(drive)
		}
		if q.page == Overview {
			ioRate = disk.sample()
		}
		if q.page == Processes {
			s.Processes = make([]Process, 0, min(maxRows, lastProcesses+lastProcesses/16))
			err := windowsProcesses(&s, &processBuf)
			lastProcesses = len(s.Processes)
			return s, err
		}
		s.net = windowsTraffic()
		if strings.Contains(request, "i") {
			s.addresses = windowsAddresses()
		}
		if strings.Contains(request, "n") {
			s.Listeners, s.ListenersAvailable = windowsListeners()
		}
		return s, nil
	})
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func windowsSystem() System {
	v := windows.RtlGetVersion()
	s := System{Name: "Windows", Architecture: runtime.GOARCH,
		Kernel: fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)}
	var user [512]uint16
	size := uint32(len(user))
	if windows.GetUserNameEx(windows.NameSamCompatible, &user[0], &size) == nil {
		s.User = clean(windows.UTF16ToString(user[:]))
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err == nil {
		name, _, _ := key.GetStringValue("ProcessorNameString")
		key.Close()
		s.Processor = clean(strings.TrimSpace(name))
	}
	return s
}

// One system snapshot avoids opening every process. Reuse the buffer only for
// this page, and copy the image names before the next query overwrites it.
func windowsProcesses(s *sample, buf *[]byte) error {
	const header = int(unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{}))
	var size uint32
	for {
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(unsafe.SliceData(*buf)), uint32(len(*buf)), &size)
		if err == nil {
			break
		}
		if err != windows.STATUS_INFO_LENGTH_MISMATCH || size <= uint32(len(*buf)) || size > 64<<20 {
			return err
		}
		*buf = make([]byte, size+size/8)
	}
	if size > uint32(len(*buf)) {
		return errInvalidSample
	}
	data := (*buf)[:size]
	for len(data) >= header {
		row := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&data[0]))
		if row.UniqueProcessID != 0 {
			if len(s.Processes) == maxRows {
				s.ProcessLimit = true
				return nil
			}
			s.Processes = append(s.Processes, Process{
				PID: int(row.UniqueProcessID), Name: clean(row.ImageName.String()),
				RSS: uint64(row.WorkingSetSize), CPU: -1,
				start: uint64(row.CreateTime), ticks: uint64(row.UserTime + row.KernelTime),
			})
		}
		offset := int(row.NextEntryOffset)
		if offset == 0 {
			return nil
		}
		if offset < header || offset > len(data) {
			return errInvalidSample
		}
		data = data[offset:]
	}
	return errInvalidSample
}

func windowsDisks(system string) []Disk {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var disks []Disk
	for letter := 'A'; letter <= 'Z'; letter, mask = letter+1, mask>>1 {
		if mask&1 == 0 {
			continue
		}
		drive := string(letter) + ":"
		root := windows.StringToUTF16Ptr(drive + `\`)
		switch windows.GetDriveType(root) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
		default:
			continue
		}
		d := Disk{Mount: drive, SystemVolume: strings.EqualFold(drive, system)}
		if windows.GetDiskFreeSpaceEx(root, &d.Available, &d.Total, nil) == nil && d.Total > 0 && d.Available <= d.Total {
			d.Used = d.Total - d.Available
			disks = append(disks, d)
		}
	}
	return disks
}

var (
	pdh          = windows.NewLazySystemDLL("pdh.dll")
	openQuery    = pdh.NewProc("PdhOpenQueryW")
	addCounter   = pdh.NewProc("PdhAddEnglishCounterW")
	collectData  = pdh.NewProc("PdhCollectQueryData")
	counterValue = pdh.NewProc("PdhGetFormattedCounterValue")
	closeQuery   = pdh.NewProc("PdhCloseQuery")
)

type diskCounters struct {
	handle   uintptr
	counters [2]uintptr
}

// Keep one query for the primary disk trend. Missing performance counters
// must not prevent the other metrics or free space from being displayed.
func (d *diskCounters) open(drive string) {
	if drive == "" || openQuery.Find() != nil || addCounter.Find() != nil ||
		collectData.Find() != nil || counterValue.Find() != nil || closeQuery.Find() != nil {
		return
	}
	var handle uintptr
	if status, _, _ := openQuery.Call(0, 0, uintptr(unsafe.Pointer(&handle))); status != 0 {
		return
	}
	d.handle = handle
	for i, counter := range []winCounter{perfRead, perfWrite} {
		path := windows.StringToUTF16Ptr(`\LogicalDisk(` + drive + `)\` + counter.field)
		if status, _, _ := addCounter.Call(d.handle, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&d.counters[i]))); status != 0 {
			d.close()
			return
		}
	}
}

func (d *diskCounters) close() {
	if d.handle != 0 {
		closeQuery.Call(d.handle)
		d.handle = 0
	}
}

func (d *diskCounters) sample() Transfer {
	if d.handle == 0 {
		return Transfer{}
	}
	if status, _, _ := collectData.Call(d.handle); status != 0 {
		return Transfer{}
	}
	const pdhFmtDouble = 0x200
	var rates [2]float64
	for i, counter := range d.counters {
		var value struct {
			status uint32
			_      uint32
			rate   float64
		}
		status, _, _ := counterValue.Call(counter, pdhFmtDouble, 0, uintptr(unsafe.Pointer(&value)))
		if status != 0 || value.status > 1 || !(value.rate >= 0 && value.rate < math.MaxInt64) {
			return Transfer{}
		}
		rates[i] = value.rate
	}
	return Transfer{Read: rates[0], Write: rates[1], Valid: true}
}
