package hostmonitor

import (
	"encoding/binary"
	"net/netip"
	"strconv"
)

// SYSTEM_PROCESSOR_PERFORMANCE_INFORMATION, in 100 ns units.
type processorTimes struct {
	idle, kernel, user uint64
	_                  [3]uint64
}

func windowsCPU(rows []processorTimes) map[string]counts {
	out := make(map[string]counts, len(rows)+1)
	var total counts
	for i, row := range rows {
		// Kernel time already includes idle time.
		c := counts{row.kernel + row.user, row.idle}
		out["cpu"+strconv.Itoa(i)] = c
		total.first += c.first
		total.second += c.second
	}
	out["cpu"] = total
	return out
}

// Each IP Helper OWNER_PID table begins with a DWORD count. Addresses,
// scope IDs and ports use network byte order; PIDs are native DWORDs.
func appendWindowsListeners(dst []Listener, data []byte, proto string, ipv6 bool) ([]Listener, bool) {
	stride, addr, port := 12, 0, 4 // MIB_UDPROW_OWNER_PID
	switch {
	case ipv6 && proto == "tcp":
		stride, port = 56, 20
	case ipv6:
		stride, port = 28, 20
	case proto == "tcp":
		stride, addr, port = 24, 4, 8
	}
	if len(data) < 4 {
		return dst, false
	}
	rows := binary.LittleEndian.Uint32(data)
	data = data[4:]
	if rows > uint32(len(data)/stride) {
		return dst, false
	}
	for ; rows > 0 && len(dst) < maxRows; rows-- {
		row := data[:stride]
		data = data[stride:]
		pid := binary.LittleEndian.Uint32(row[stride-4:])
		if pid == 0 {
			continue
		}
		var ip netip.Addr
		if ipv6 {
			ip = netip.AddrFrom16([16]byte(row))
			if scope := binary.BigEndian.Uint32(row[16:]); scope != 0 {
				ip = ip.WithZone(strconv.FormatUint(uint64(scope), 10))
			}
		} else {
			ip = netip.AddrFrom4([4]byte(row[addr:]))
		}
		at := netip.AddrPortFrom(ip, binary.BigEndian.Uint16(row[port:]))
		dst = append(dst, Listener{Protocol: proto, Address: at.String(), Process: "PID " + strconv.FormatUint(uint64(pid), 10)})
	}
	return dst, true
}
