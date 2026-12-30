package hostmonitor

import (
	"bufio"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
)

type Page uint8

const (
	Overview Page = iota
	Processes
	Network
)

type CPU struct {
	ID    int
	Usage float64
}

type Memory struct {
	Total, Available, Free, Buffers, Cached uint64
}

type Transfer struct {
	Read, Write float64
	Valid       bool
}

type Interface struct {
	Name, Addresses string
	Traffic         Transfer
}

type Disk struct {
	Mount                  string
	Total, Used, Available uint64
	IO                     Transfer
	device                 string
	SystemVolume           bool
}

type Process struct {
	PID          int
	Name         string
	CPU          float64
	RSS          uint64
	start, ticks uint64
}

type Listener struct {
	Protocol, Address, Process string
}

type System struct {
	Name, Kernel, User                           string
	Manufacturer, Model, Processor, Architecture string
	DiskCapacity                                 uint64
	GPU                                          []string
}

type Snapshot struct {
	CPU                float64
	LogicalCPUs        int
	Cores              []CPU
	Memory             Memory
	Load               [3]string
	Uptime             float64
	Network            Transfer
	Interfaces         []Interface
	Disks              []Disk
	Processes          []Process
	ProcessLimit       bool
	Listeners          []Listener
	ListenersAvailable bool
	Users              []string
	System             System
}

type counts struct{ first, second uint64 }

func (s *Snapshot) CPUCount() int { return max(s.LogicalCPUs, len(s.Cores)) }

type sample struct {
	mac bool
	Snapshot
	cpu, net, io          map[string]counts
	reclaimable, pageSize uint64
	addresses             map[string]string
	mounts                map[string]string
	parents               map[string]string
}

const (
	maxRows       = 8192
	maxFrameBytes = 4 << 20
)

var (
	ErrUnsupported   = errors.New("hostmonitor: system metrics unavailable")
	errInvalidSample = errors.New("hostmonitor: invalid or incomplete snapshot")
)

type reader struct {
	*bufio.Scanner
	lastProcesses int
}

func newReader(output io.Reader) *reader {
	r := bufio.NewScanner(output)
	r.Buffer(make([]byte, 8<<10), 64<<10)
	return &reader{Scanner: r}
}

func (r *reader) sample() (s sample, err error) {
	s.Uptime = -1
	s.cpu = make(map[string]counts)
	s.net = make(map[string]counts)
	section := ""
	systemLine := 0
	bytesRead := 0
	for r.Scan() {
		raw := r.Bytes()
		bytesRead += len(raw) + 1
		if bytesRead > maxFrameBytes {
			return s, errInvalidSample
		}
		line := string(raw)
		switch line {
		case "=unsupported":
			return s, ErrUnsupported
		case "=end":
			if _, ok := s.cpu["cpu"]; !ok || s.Memory.Total == 0 || s.Uptime < 0 || section == "" {
				return s, errInvalidSample
			}
			r.lastProcesses = len(s.Processes)
			return s, nil
		case "=basic", "=disk", "=mounts", "=parents", "=diskio", "=processes", "=addresses", "=listeners", "=users", "=system", "=hardware", "=gpu":
			section = line
			continue
		}
		switch section {
		case "=basic":
			s.basic(line)
		case "=processes":
			if line == "!" {
				s.ProcessLimit = true
			} else if len(s.Processes) < maxRows {
				if p, ok := parseProcess(line); ok {
					// The UI can still be reading the last snapshot. Reuse only its size.
					if s.Processes == nil && r.lastProcesses > 0 {
						s.Processes = make([]Process, 0, min(maxRows, r.lastProcesses+r.lastProcesses/16))
					}
					s.Processes = append(s.Processes, p)
				}
			}
		case "=disk":
			if d, ok := parseDisk(line); ok && len(s.Disks) < 512 {
				s.Disks = append(s.Disks, d)
			}
		case "=diskio":
			name, c, ok := parseCounts(line)
			if ok && len(s.io) < maxRows {
				if s.io == nil {
					s.io = make(map[string]counts)
				}
				s.io[name] = c
			}
		case "=parents":
			s.addParent(line)
		case "=mounts":
			fields := strings.Fields(line)
			if len(fields) > 6 && len(s.mounts) < maxRows {
				if s.mounts == nil {
					s.mounts = make(map[string]string)
				}
				s.mounts[mountEscapes.Replace(fields[4])] = fields[2]
			}
		case "=addresses":
			s.address(line)
		case "=listeners":
			if line == "!ok" {
				s.ListenersAvailable = true
			} else if len(s.Listeners) < maxRows {
				if l, ok := parseListener(line); ok {
					s.Listeners = append(s.Listeners, l)
				}
			}
		case "=users":
			if user, _, ok := strings.Cut(line, " "); ok && user != "" && len(s.Users) < 256 {
				s.Users = append(s.Users, user)
			}
		case "=system":
			switch systemLine {
			case 0:
				s.System.Kernel = clean(line)
			case 1:
				s.System.User = clean(line)
			case 2:
				s.pageSize = number(strings.TrimSpace(line))
			case 3:
				s.System.Name = strings.Trim(clean(line), "\"'")
			}
			systemLine++
		case "=hardware":
			s.System.readHardware(line)
		case "=gpu":
			if line != "" && len(s.System.GPU) < 32 {
				s.System.GPU = append(s.System.GPU, clean(line))
			}
		}
	}
	if err := r.Err(); err != nil {
		return s, err
	}
	return s, io.ErrUnexpectedEOF
}

func (s *System) readHardware(line string) {
	key, value, ok := strings.Cut(line, "\t")
	if !ok {
		return
	}
	value = strings.TrimSpace(clean(value))
	switch key {
	case "processor":
		s.Processor = value
	case "arch":
		s.Architecture = value
	case "vendor":
		s.Manufacturer = hardwareIdentifier(value)
	case "model":
		s.Model = hardwareIdentifier(value)
	case "disk-sectors":
		// The kernel exposes whole disk sizes in 512-byte sectors, even
		// when a device uses a larger logical or physical block size.
		sectors := number(value)
		if sectors <= (math.MaxInt64-s.DiskCapacity)/512 {
			s.DiskCapacity += sectors * 512
		}
	}
}

func hardwareIdentifier(value string) string {
	switch strings.ToLower(value) {
	case "to be filled by o.e.m.", "default string", "system product name", "system manufacturer", "not specified", "none":
		return ""
	}
	return value
}

func number(value string) uint64 {
	n, _ := strconv.ParseUint(value, 10, 64)
	return n
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

func parseCounts(line string) (string, counts, bool) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return "", counts{}, false
	}
	return fields[0], counts{number(fields[1]), number(fields[2])}, true
}

func (s *sample) addParent(line string) {
	if child, parent, ok := strings.Cut(line, " "); ok && child != "" && parent != "" && len(s.parents) < maxRows {
		if s.parents == nil {
			s.parents = make(map[string]string)
		}
		s.parents[child] = parent
	}
}

func (s *sample) basic(line string) {
	f := strings.Fields(line)
	if len(f) < 2 {
		return
	}
	switch f[0] {
	case "net":
		if len(f) == 4 && len(s.net) < maxRows {
			name := strings.TrimSuffix(f[1], ":")
			s.net[name] = counts{number(f[2]), number(f[3])}
		}
	case "load":
		if len(f) == 4 {
			copy(s.Load[:], f[1:])
		}
	case "uptime":
		if uptime, err := strconv.ParseFloat(f[1], 64); err == nil && !math.IsNaN(uptime) && !math.IsInf(uptime, 0) {
			s.Uptime = uptime
		}
	case "MemTotal:", "MemAvailable:", "MemFree:", "Buffers:", "Cached:",
		"SReclaimable:":
		s.memoryField(f[0], number(f[1])*1024)
	default:
		if !strings.HasPrefix(f[0], "cpu") || len(f) < 5 || len(s.cpu) >= maxRows {
			return
		}
		if f[0] != "cpu" {
			if _, err := strconv.ParseUint(f[0][3:], 10, 32); err != nil {
				return
			}
		}
		var c counts
		for i, value := range f[1:min(9, len(f))] {
			ticks := number(value)
			c.first += ticks
			if i == 3 || i == 4 {
				c.second += ticks
			}
		}
		s.cpu[f[0]] = c
	}
}

func (s *sample) memoryField(key string, value uint64) {
	m := &s.Memory
	switch key {
	case "MemTotal:":
		m.Total = value
	case "MemAvailable:":
		m.Available = value
	case "MemFree:":
		m.Free = value
	case "Buffers:":
		m.Buffers = value
	case "Cached:":
		m.Cached = value
	case "SReclaimable:":
		s.reclaimable = value
	}
}

var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")

func parseDisk(line string) (Disk, bool) {
	// A mount path may contain spaces. Only the first five columns are fixed.
	var parts [5]string
	for i := range parts {
		field, rest, ok := cutField(line)
		if !ok {
			return Disk{}, false
		}
		parts[i], line = field, rest
	}
	total := number(parts[1])
	if total == 0 || !strings.HasPrefix(line, "/") {
		return Disk{}, false
	}
	return Disk{
		Mount: clean(line), device: parts[0],
		Total: total * 1024, Used: number(parts[2]) * 1024, Available: number(parts[3]) * 1024,
	}, true
}

func auxiliaryMount(source, mount string) bool {
	// Containers can use an overlay as their only root filesystem.
	if mount == "/" {
		return false
	}
	switch source {
	case "tmpfs", "devtmpfs", "udev", "devfs", "ramfs", "shm", "overlay", "none":
		return true
	}
	switch mount {
	case "/boot", "/boot/efi", "/efi", "/run", "/etc/hosts", "/etc/hostname", "/etc/resolv.conf":
		return true
	}
	top, _, _ := strings.Cut(strings.TrimPrefix(mount, "/"), "/")
	switch top {
	case "dev", "proc", "sys", "snap":
		return true
	}
	return strings.HasPrefix(mount, "/run/credentials/") || strings.HasPrefix(mount, "/var/lib/snapd/snap/")
}

func cutField(line string) (string, string, bool) {
	line = strings.TrimLeft(line, " \t")
	i := strings.IndexAny(line, " \t")
	if i < 0 {
		return "", "", false
	}
	return line[:i], strings.TrimLeft(line[i:], " \t"), true
}

func parseProcess(line string) (Process, bool) {
	var values [5]uint64
	for i := range values {
		field, rest, ok := cutField(line)
		if !ok {
			return Process{}, false
		}
		values[i], line = number(field), rest
	}
	if values[0] == 0 || values[0] > 1<<31-1 || line == "" {
		return Process{}, false
	}
	return Process{PID: int(values[0]), Name: clean(line), CPU: -1,
		start: values[3], ticks: values[1] + values[2], RSS: values[4]}, true
}

func (s *sample) address(line string) {
	fields := strings.Fields(line)
	if len(fields) < 4 || (fields[2] != "inet" && fields[2] != "inet6") {
		return
	}
	name, _, _ := strings.Cut(fields[1], "@")
	if s.addresses == nil {
		s.addresses = make(map[string]string)
	}
	address, _, _ := strings.Cut(fields[3], "/")
	if old := s.addresses[name]; len(old) < 160 && len(s.addresses) < maxRows {
		if old != "" {
			address = old + " · " + address
		}
		s.addresses[name] = clean(address)
	}
}

func parseListener(line string) (Listener, bool) {
	fields := strings.Fields(line)
	if len(fields) < 6 || (fields[0] != "tcp" && fields[0] != "udp") {
		return Listener{}, false
	}
	l := Listener{Protocol: fields[0], Address: clean(fields[4])}
	if _, value, ok := strings.Cut(line, "users:((\""); ok {
		if name, rest, found := strings.Cut(value, "\",pid="); found {
			pid, _, _ := strings.Cut(rest, ",")
			l.Process = clean(name + " · " + pid)
		}
	}
	return l, true
}
