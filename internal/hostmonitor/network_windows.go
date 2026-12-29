package hostmonitor

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func windowsTraffic() map[string]counts {
	var table *windows.MibIfTable2
	if windows.GetIfTable2Ex(windows.MibIfTableNormal, &table) != nil || table == nil {
		return nil
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	rows := unsafe.Slice(&table.Table[0], table.NumEntries)
	net := make(map[string]counts)
	for i := range rows {
		r := &rows[i]
		if r.OperStatus == windows.IfOperStatusUp && r.Type != windows.IF_TYPE_SOFTWARE_LOOPBACK {
			net[windows.UTF16ToString(r.Alias[:])] = counts{r.InOctets, r.OutOctets}
		}
	}
	return net
}

func windowsAddresses() map[string]string {
	const flags = windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	for size := uint32(15000); size > 0 && size <= maxFrameBytes; {
		buf := make([]byte, size)
		head := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, head, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW && size > uint32(len(buf)) {
			continue
		}
		if err != nil || size == 0 {
			break
		}
		out := make(map[string]string)
		for nic := head; nic != nil; nic = nic.Next {
			var addresses []string
			for u := nic.FirstUnicastAddress; u != nil && len(addresses) < 8; u = u.Next {
				if ip := u.Address.IP(); ip != nil && !ip.IsLoopback() {
					addresses = append(addresses, ip.String())
				}
			}
			out[windows.UTF16PtrToString(nic.FriendlyName)] = strings.Join(addresses, " · ")
		}
		return out
	}
	return nil
}

var (
	ipHelper = windows.NewLazySystemDLL("iphlpapi.dll")
	tcpTable = ipHelper.NewProc("GetExtendedTcpTable")
	udpTable = ipHelper.NewProc("GetExtendedUdpTable")
)

func windowsListeners() ([]Listener, bool) {
	const tcpOwnerPIDListener, udpOwnerPID = 3, 1
	buf := make([]byte, 4096)
	var listeners []Listener
	available := false
	for _, table := range []struct {
		proc  *windows.LazyProc
		proto string
		class uintptr
	}{{tcpTable, "tcp", tcpOwnerPIDListener}, {udpTable, "udp", udpOwnerPID}} {
		for _, family := range []uintptr{windows.AF_INET, windows.AF_INET6} {
			for {
				size := uint32(len(buf))
				status, _, _ := table.proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 1, family, table.class, 0)
				if status == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) && size > uint32(len(buf)) && size <= maxFrameBytes {
					buf = make([]byte, size)
					continue
				}
				if status == 0 && size <= uint32(len(buf)) {
					var ok bool
					listeners, ok = appendWindowsListeners(listeners, buf[:size], table.proto, family == windows.AF_INET6)
					available = available || ok
				}
				break
			}
		}
	}
	return listeners, available
}
