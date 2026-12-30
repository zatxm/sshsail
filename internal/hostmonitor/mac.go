package hostmonitor

import (
	"io"
	"math"
	"strconv"
	"strings"
)

func (r *reader) macSample() (s sample, err error) {
	s.mac = true
	s.CPU, s.Uptime = -1, -1
	s.net = map[string]counts{}
	s.mounts = map[string]string{"/": "root"}
	var page, available uint64
	var free, inactive bool
	var storage []counts
	size := 0
	for r.Scan() {
		size += len(r.Bytes()) + 1
		if size > maxFrameBytes {
			return s, errInvalidSample
		}
		line := r.Text()
		key, value, _ := strings.Cut(line, " ")
		value = strings.TrimSpace(value)
		switch key {
		case "=unsupported":
			return s, ErrUnsupported
		case "=end":
			if len(storage) == 1 {
				s.io = map[string]counts{"root": storage[0]}
			}
			if s.Memory.Total != 0 {
				if !free || !inactive || s.Uptime < 0 || page < 1024 || page > 1<<20 || available > math.MaxInt64/page {
					return s, errInvalidSample
				}
				s.Memory.Available = min(s.Memory.Total, available*page)
			}
			return s, nil
		case "cpu":
			f := strings.Fields(value)
			if len(f) >= 6 {
				user, e := strconv.ParseFloat(strings.TrimSuffix(f[2], "%"), 64)
				sys, e2 := strconv.ParseFloat(strings.TrimSuffix(f[4], "%"), 64)
				if e == nil && e2 == nil && user >= 0 && sys >= 0 && user+sys <= 101 {
					s.CPU = min(100, user+sys)
				}
			}
		case "cores":
			s.LogicalCPUs = int(min(number(value), maxRows))
		case "total":
			s.Memory.Total = number(value)
		case "elapsed":
			now, boot, ok := strings.Cut(value, " ")
			if ok && number(boot) > 0 && number(now) >= number(boot) {
				s.Uptime = float64(number(now) - number(boot))
			}
		case "page":
			page = number(value)
		case "free", "inactive", "speculative":
			n, e := strconv.ParseUint(value, 10, 64)
			if e != nil || n > math.MaxInt64-available {
				return s, errInvalidSample
			}
			free = free || key == "free"
			inactive = inactive || key == "inactive"
			available += n
		case "load", "net":
			s.basic(line)
		case "addr":
			name, addr, ok := strings.Cut(value, " ")
			if ok && len(s.addresses) < maxRows {
				s.address("0 " + name + " inet " + addr)
			}
		case "kernel":
			s.System.Kernel = clean(value)
		case "os":
			s.System.Name = "macOS " + clean(value)
		case "user":
			s.System.User = clean(value)
		case "userlogin":
			if len(s.Users) < 256 {
				s.Users = append(s.Users, clean(value))
			}
		case "model":
			s.System.Model = clean(value)
		case "chip":
			s.System.Processor = clean(value)
		case "arch":
			s.System.Architecture = clean(value)
		case "io":
			// Only attribute a physical counter to / when there is a single device.
			if len(storage) < 2 {
				if pair, ok := macIO(value); ok {
					storage = append(storage, pair)
				}
			}
		case "parent":
			s.addParent(value)
		case "disk":
			if d, ok := parseDisk(value); ok && len(s.Disks) < 512 {
				if d.Mount == "/" {
					// APFS system and data volumes share this free space.
					d.Used = d.Total - min(d.Available, d.Total)
				} else if strings.HasPrefix(d.Mount, "/System/Volumes/") {
					continue
				}
				s.Disks = append(s.Disks, d)
			}
		case "proc":
			if p, ok := macProcess(value); ok && len(s.Processes) < maxRows {
				s.Processes = append(s.Processes, p)
			}
		case "truncated":
			s.ProcessLimit = true
		case "ports":
			s.ListenersAvailable = true
		case "listen":
			proto, addr, ok := strings.Cut(value, " ")
			i := strings.LastIndexByte(addr, '.')
			if !ok || (proto != "tcp" && proto != "udp") || i < 1 || number(addr[i+1:]) == 0 || len(s.Listeners) >= maxRows {
				continue
			}
			host := clean(addr[:i])
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			s.Listeners = append(s.Listeners, Listener{Protocol: proto, Address: host + ":" + addr[i+1:]})
		}
	}
	if r.Err() != nil {
		return s, r.Err()
	}
	return s, io.ErrUnexpectedEOF
}

func macProcess(value string) (Process, bool) {
	var p Process
	pid, value, _ := cutField(value)
	pcpu, value, _ := cutField(value)
	rss, name, ok := cutField(value)
	cpu, err := strconv.ParseFloat(pcpu, 64)
	if !ok || name == "" || number(pid) == 0 || number(pid) > math.MaxInt32 || err != nil || cpu < 0 || math.IsNaN(cpu) || math.IsInf(cpu, 0) {
		return p, false
	}
	return Process{PID: int(number(pid)), Name: clean(name), CPU: cpu, RSS: number(rss) * 1024}, true
}

func macIO(line string) (counts, bool) {
	read := func(key string) (uint64, error) {
		_, tail, _ := strings.Cut(line, key)
		tail = strings.TrimLeft(tail, " =")
		head, _, _ := strings.Cut(tail, ",")
		return strconv.ParseUint(strings.TrimRight(head, " }"), 10, 64)
	}
	r, er := read("\"Bytes (Read)\"")
	w, ew := read("\"Bytes (Write)\"")
	return counts{r, w}, er == nil && ew == nil
}

func macCPU(ticks []uint32) map[string]counts {
	out := make(map[string]counts, 1+len(ticks)/4)
	var all counts
	for i := 0; i+3 < len(ticks); i += 4 {
		c := counts{uint64(ticks[i]) + uint64(ticks[i+1]) + uint64(ticks[i+2]) + uint64(ticks[i+3]), uint64(ticks[i+2])}
		out["cpu"+strconv.Itoa(i/4)] = c
		all.first += c.first
		all.second += c.second
	}
	out["cpu"] = all
	return out
}
