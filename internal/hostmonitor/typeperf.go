package hostmonitor

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// SSH only. The only variable names are validated Perflib translations.
type winRun func(context.Context, []string, func(io.Reader) error) error

func windowsCommand(args []string) string {
	var b strings.Builder
	for i, arg := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		if strings.ContainsAny(arg, " ()|") {
			b.WriteByte('"')
			b.WriteString(arg)
			b.WriteByte('"')
		} else {
			b.WriteString(arg)
		}
	}
	return b.String()
}

func (run winRun) output(ctx context.Context, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var data []byte
	err := run(ctx, args, func(out io.Reader) error {
		var err error
		data, err = io.ReadAll(io.LimitReader(out, maxFrameBytes+1))
		if len(data) > maxFrameBytes {
			return errInvalidSample
		}
		return err
	})
	if err != nil {
		return ""
	}
	return string(data)
}

func windowsEncoding(cp string) encoding.Encoding {
	switch strings.TrimSpace(cp) {
	case "936":
		return simplifiedchinese.GBK
	case "950":
		return traditionalchinese.Big5
	case "932":
		return japanese.ShiftJIS
	case "866":
		return charmap.CodePage866
	case "850":
		return charmap.CodePage850
	case "437":
		return charmap.CodePage437
	}
	return nil
}

func decodeWin(data string, enc encoding.Encoding) string {
	if enc != nil && !utf8.ValidString(data) {
		if text, err := enc.NewDecoder().String(data); err == nil {
			return text
		}
	}
	return strings.ToValidUTF8(data, "�")
}

type winCounter struct {
	object, field string
	instances     bool
}

var (
	perfCPU       = winCounter{"Processor", "% Processor Time", true}
	perfAvailable = winCounter{"Memory", "Available Bytes", false}
	perfTotal     = winCounter{"NUMA Node Memory", "Total MBytes", true}
	perfUptime    = winCounter{"System", "System Up Time", false}
	perfRX        = winCounter{"Network Interface", "Bytes Received/sec", true}
	perfTX        = winCounter{"Network Interface", "Bytes Sent/sec", true}
	perfRead      = winCounter{"LogicalDisk", "Disk Read Bytes/sec", true}
	perfWrite     = winCounter{"LogicalDisk", "Disk Write Bytes/sec", true}
	perfDiskRead  = winCounter{"PhysicalDisk", "Disk Read Bytes/sec", true}
	perfDiskWrite = winCounter{"PhysicalDisk", "Disk Write Bytes/sec", true}
	perfSpace     = winCounter{"LogicalDisk", "Free Megabytes", true}
	perfFree      = winCounter{"LogicalDisk", "% Free Space", true}
	perfPID       = winCounter{"Process", "ID Process", true}
	perfUsage     = winCounter{"Process", "% Processor Time", true}
	perfRSS       = winCounter{"Process", "Working Set", true}
)

func countersFor(page Page) []winCounter {
	list := []winCounter{perfCPU, perfAvailable, perfTotal, perfUptime}
	if page == Processes {
		return append(list, perfPID, perfUsage, perfRSS)
	}
	list = append(list, perfRX, perfTX)
	if page == Overview {
		list = append(list, perfRead, perfWrite, perfSpace, perfFree)
	}
	return list
}

type translations map[string]string

func (t translations) name(s string) string {
	if n := t[s]; n != "" {
		return n
	}
	return s
}

// Perflib stores alternating numeric IDs and localized names. Only keep
// translations for our fixed counters. Never pass shell syntax through SSH.
func counterTranslations(english, local string, counters []winCounter) translations {
	index := func(data string) map[string]string {
		_, data, _ = strings.Cut(data, "REG_MULTI_SZ")
		parts := strings.SplitN(strings.TrimSpace(data), "|", 1<<17)
		names := map[string]string{}
		for i := 0; i+1 < len(parts); i += 2 {
			if number(parts[i]) != 0 {
				names[parts[i]] = parts[i+1]
			}
		}
		return names
	}
	en, other := index(english), index(local)
	t := translations{}
	for id, key := range en {
		name := other[id]
		if name == "" || len(name) > 128 || strings.Count(name, "%") > strings.Count(key, "%") || strings.IndexFunc(name, func(r rune) bool {
			return !(unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || strings.ContainsRune(" .%_/-()", r))
		}) >= 0 {
			continue
		}
		for _, counter := range counters {
			if strings.EqualFold(counter.object, key) {
				t[counter.object] = strings.Clone(name)
			}
			if strings.EqualFold(counter.field, key) {
				t[counter.field] = strings.Clone(name)
			}
		}
	}
	return t
}

func typeperfArgs(q query, counters []winCounter, t translations) []string {
	args := []string{"typeperf.exe", "-f", "CSV", "-si", strconv.Itoa(max(1, int(q.interval/time.Second)))}
	if q.once || q.page == Processes {
		// Refresh wildcard instances on each process sample as PIDs come and go.
		args = append(args, "-sc", "1")
		args[4] = "1"
	}
	for _, c := range counters {
		object := t.name(c.object)
		if c.instances {
			object += "(*)"
		}
		args = append(args, "\\"+object+"\\"+t.name(c.field))
	}
	return args
}

type perfColumn struct {
	counter  winCounter
	instance string
}

func perfHeader(fields []string, counters []winCounter, t translations) []perfColumn {
	cols := make([]perfColumn, len(fields))
	for i, path := range fields {
		last := strings.LastIndexByte(path, '\\')
		if last < 1 {
			continue
		}
		object, field := path[:last], path[last+1:]
		object = object[strings.LastIndexByte(object, '\\')+1:]
		for _, c := range counters {
			if !strings.EqualFold(field, t.name(c.field)) {
				continue
			}
			name := t.name(c.object)
			if !c.instances && strings.EqualFold(name, object) {
				cols[i] = perfColumn{counter: c}
			} else if c.instances && len(object) > len(name)+2 && strings.EqualFold(object[:len(name)], name) && object[len(name)] == '(' && strings.HasSuffix(object, ")") {
				cols[i] = perfColumn{c, clean(object[len(name)+1 : len(object)-1])}
			}
		}
	}
	return cols
}

type winVolume struct {
	io        Transfer
	free, pct float64
}

func perfSample(cols []perfColumn, values []string, drive string) (Snapshot, error) {
	s := Snapshot{CPU: -1, Uptime: -1}
	if len(cols) != len(values) {
		return s, errInvalidSample
	}
	disks := map[string]winVolume{}
	var physical map[string]Transfer
	var topology sample
	network := map[string]Transfer{}
	procs := map[string]Process{}
	var haveFree bool
	var totalMB float64
	for i, col := range cols {
		if col.counter.object == "" {
			continue
		}
		v, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(values[i]), ",", ".", 1), 64)
		if err != nil || math.IsInf(v, 0) || math.IsNaN(v) || v < 0 || v > math.MaxInt64 {
			continue
		}
		id := col.instance
		if strings.EqualFold(id, "_Total") {
			switch col.counter {
			case perfCPU:
				s.CPU = min(100, v)
			case perfTotal:
				totalMB = v
			}
			continue
		}
		switch col.counter {
		case perfCPU:
			if n, err := strconv.ParseUint(id, 10, 16); err == nil && len(s.Cores) < maxRows {
				s.Cores = append(s.Cores, CPU{int(n), min(v, 100)})
			}
		case perfAvailable:
			s.Memory.Available = uint64(v)
			haveFree = true
		case perfTotal:
			if v < 1<<40 {
				s.Memory.Total += uint64(v) * (1 << 20)
			}
		case perfUptime:
			s.Uptime = v
		case perfRX, perfTX:
			if len(network) > maxRows {
				continue
			}
			x := network[id]
			x.Valid = true
			if col.counter == perfRX {
				x.Read = v
			} else {
				x.Write = v
			}
			network[id] = x
		case perfDiskRead, perfDiskWrite:
			// PDH names a disk by its number and drive letters, e.g. "0 C: D:".
			disk, drives, ok := strings.Cut(id, " ")
			if !ok || len(physical) >= 512 {
				continue
			}
			if physical == nil {
				physical = make(map[string]Transfer)
				topology.parents = make(map[string]string)
			}
			rate := physical[disk]
			if !rate.Valid {
				for drive := range strings.FieldsSeq(drives) {
					if len(drive) == 2 && drive[1] == ':' {
						topology.parents[drive] = disk
					}
				}
			}
			rate.Valid = true
			if col.counter == perfDiskRead {
				rate.Read = v
			} else {
				rate.Write = v
			}
			physical[disk] = rate
		case perfRead, perfWrite, perfSpace, perfFree:
			if len(disks) > 512 {
				continue
			}
			x := disks[id]
			switch col.counter {
			case perfRead:
				x.io.Read = v
				x.io.Valid = true
			case perfWrite:
				x.io.Write = v
				x.io.Valid = true
			case perfSpace:
				x.free = v
			case perfFree:
				x.pct = v
			}
			disks[id] = x
		case perfPID, perfUsage, perfRSS:
			if strings.EqualFold(id, "Idle") {
				continue
			}
			p, ok := procs[id]
			if !ok {
				if len(procs) >= maxRows {
					s.ProcessLimit = true
					continue
				}
				p.Name = id
				p.CPU = -1
				if k := strings.LastIndexByte(id, '#'); k >= 0 && number(id[k+1:]) > 0 {
					p.Name = id[:k]
				}
			}
			switch col.counter {
			case perfPID:
				if v < 1<<32 {
					p.PID = int(v)
				}
			case perfUsage:
				p.CPU = v
			case perfRSS:
				p.RSS = uint64(v)
			}
			procs[id] = p
		}
	}
	if totalMB > 0 && totalMB < 1<<40 {
		s.Memory.Total = uint64(totalMB) * (1 << 20)
	}
	if !haveFree || s.Memory.Total == 0 || s.Memory.Total > math.MaxInt64 {
		return s, errInvalidSample
	}
	slices.SortFunc(s.Cores, func(a, b CPU) int { return a.ID - b.ID })
	if s.CPU < 0 && len(s.Cores) > 0 {
		s.CPU = 0
		for _, c := range s.Cores {
			s.CPU += c.Usage / float64(len(s.Cores))
		}
	}
	if s.CPU < 0 {
		return s, errInvalidSample
	}
	for name, x := range network {
		s.Network.Read += x.Read
		s.Network.Write += x.Write
		s.Network.Valid = true
		s.Interfaces = append(s.Interfaces, Interface{Name: name, Traffic: x})
	}
	slices.SortFunc(s.Interfaces, func(a, b Interface) int { return strings.Compare(a.Name, b.Name) })
	for name, x := range disks {
		if x.pct <= 0 || x.pct > 100 || x.free <= 0 {
			continue
		}
		// LogicalDisk exposes free MiB and percentage, so capacity is approximate.
		size := x.free * (1 << 20) * 100 / x.pct
		if size >= math.MaxInt64 {
			continue
		}
		free := uint64(x.free * (1 << 20))
		d := Disk{SystemVolume: strings.EqualFold(name, drive), Mount: name, Available: free, Total: uint64(size), Used: uint64(size) - free, IO: x.io}
		if disk := topology.parents[name]; disk != "" {
			d.IO = physical[disk]
		}
		d.device = name
		s.Disks = append(s.Disks, d)
	}
	slices.SortFunc(s.Disks, compareDisks)
	if len(topology.parents) > 0 {
		s.Disks = topology.groupDisks(s.Disks)
	}
	for _, p := range procs {
		if p.PID > 0 {
			s.Processes = append(s.Processes, p)
		}
	}
	slices.SortFunc(s.Processes, func(a, b Process) int { return a.PID - b.PID })
	return s, nil
}

// typeperf writes a PDH header followed by one CSV record per interval.
// Ignore its progress spinner and the localized final status line.
func readPerf(out io.Reader, enc encoding.Encoding, counters []winCounter, t translations, drive string, publish func(Snapshot)) error {
	r := bufio.NewScanner(out)
	r.Buffer(make([]byte, 16<<10), maxFrameBytes)
	var cols []perfColumn
	skipped := 0
	for r.Scan() {
		text := r.Text()
		skipped += len(text) + 1
		if skipped > maxFrameBytes {
			return errInvalidSample
		}
		pos := strings.IndexByte(text, '"')
		if pos < 0 {
			continue
		}
		if strings.Count(text, ",") > maxRows*9 {
			return errInvalidSample
		}
		csvLine := csv.NewReader(strings.NewReader(decodeWin(text[pos:], enc)))
		values, err := csvLine.Read()
		if err != nil || len(values) < 2 {
			continue
		}
		if strings.HasPrefix(values[0], "(PDH-CSV") {
			cols = perfHeader(values, counters, t)
			skipped = 0
			continue
		}
		if cols == nil {
			continue
		}
		sample, err := perfSample(cols, values, drive)
		if err != nil {
			return err
		}
		publish(sample)
		skipped = 0
	}
	return r.Err()
}

func winListeners(output string) []Listener {
	var result []Listener
	for line := range strings.SplitSeq(output, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		switch f[0] {
		case "TCP":
			// Foreign port zero identifies a listener without translating state names.
			if len(f) < 5 || !strings.HasSuffix(f[2], ":0") {
				continue
			}
		case "UDP":
			if f[2] != "*:*" {
				continue
			}
		default:
			continue
		}
		pid := f[len(f)-1]
		if number(pid) == 0 {
			continue
		}
		result = append(result, Listener{Protocol: strings.ToLower(f[0]), Address: clean(f[1]), Process: "PID " + pid})
		if len(result) == maxRows {
			break
		}
	}
	return result
}

// Match adapter descriptions, not translated field labels or adapter order.
// PDH replaces parentheses and slashes in interface instance names.
func adapterKey(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

func winAddresses(output string, interfaces []Interface) map[string]string {
	names := map[string]string{}
	for _, nic := range interfaces {
		names[adapterKey(nic.Name)] = nic.Name
	}
	addresses := map[string]string{}
	name := ""
	for line := range strings.SplitSeq(output, "\n") {
		if len(line) == 0 || line[0] != ' ' && line[0] != '\t' {
			name = ""
			continue
		}
		label, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if id := names[adapterKey(value)]; id != "" {
			name = id
			continue
		}
		if name == "" || (!strings.Contains(label, "IPv4") && !strings.Contains(label, "IPv6")) {
			continue
		}
		value, _, _ = strings.Cut(value, "(")
		addr, err := netip.ParseAddr(strings.TrimSpace(value))
		if err != nil || addr.IsLoopback() || len(addresses[name]) > 160 {
			continue
		}
		if addresses[name] != "" {
			addresses[name] += " · "
		}
		addresses[name] += addr.String()
	}
	return addresses
}

func registryValue(output string) string {
	for line := range strings.SplitSeq(output, "\n") {
		if _, s, ok := strings.Cut(line, "REG_SZ"); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func collectWindows(parent context.Context, q query, publish func(Snapshot), run winRun) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	counters := countersFor(q.page)
	if q.wholeDisks {
		counters = append(counters, perfDiskRead, perfDiskWrite)
	}
	cp := registryValue(run.output(ctx, "reg.exe", "query", "HKLM\\SYSTEM\\CurrentControlSet\\Control\\Nls\\CodePage", "/v", "OEMCP"))
	enc := windowsEncoding(cp)
	drive := ""
	sys := System{Name: "Windows"}
	if q.page == Overview {
		drive = strings.Trim(strings.TrimSpace(run.output(ctx, "cmd.exe", "/d", "/c", "echo", "%SystemDrive%")), "\"")
		if !q.once {
			sys.Processor = clean(decodeWin(registryValue(run.output(ctx, "reg.exe", "query", "HKLM\\HARDWARE\\DESCRIPTION\\System\\CentralProcessor\\0", "/v", "ProcessorNameString")), enc))
			sys.User = clean(strings.TrimSpace(decodeWin(run.output(ctx, "whoami.exe"), enc)))
		}
	}
	var nextPorts, nextAddresses time.Time
	var addresses map[string]string
	var ports []Listener
	var names translations
	var listenersReady bool
	refreshPorts := func() {
		data := run.output(ctx, "netstat.exe", "-ano")
		listenersReady = data != ""
		ports = winListeners(data)
		nextPorts = time.Now().Add(listenerInterval)
	}
	if q.page == Network && q.listeners {
		refreshPorts()
	}
	for {
		start := time.Now()
		received := false
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		args := typeperfArgs(q, counters, names)
		timeout := q.interval + sampleTimeout
		deadline := time.AfterFunc(timeout, func() { cancel(ErrTimeout) })
		err := run(ctx, args, func(out io.Reader) error {
			return readPerf(out, enc, counters, names, drive, func(s Snapshot) {
				deadline.Stop()
				if ctx.Err() != nil {
					return
				}
				received = true
				s.System = sys
				if q.page == Network {
					if len(s.Interfaces) > 0 && time.Now().After(nextAddresses) {
						addresses = winAddresses(decodeWin(run.output(ctx, "ipconfig.exe", "/all"), enc), s.Interfaces)
						nextAddresses = time.Now().Add(slowInterval)
					}
					for i, nic := range s.Interfaces {
						s.Interfaces[i].Addresses = addresses[nic.Name]
					}
					if q.listeners && time.Now().After(nextPorts) {
						refreshPorts()
					}
				}
				s.Listeners, s.ListenersAvailable = ports, listenersReady
				publish(s)
				deadline.Reset(timeout)
			})
		})
		deadline.Stop()
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if !received && names == nil && !errors.Is(err, context.Canceled) {
			// Only consult the two language tables when English counters failed.
			table := func(key string) string {
				return decodeWin(run.output(ctx, "reg.exe", "query", "HKLM\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion\\Perflib\\"+key, "/v", "Counter", "/se", "|"), enc)
			}
			names = counterTranslations(table("009"), table("CurrentLanguage"), counters)
			if len(names) > 0 {
				continue
			}
		}
		if !received && q.wholeDisks && ctx.Err() == nil {
			// PhysicalDisk counters can be disabled independently of LogicalDisk.
			q.wholeDisks = false
			counters = countersFor(q.page)
			continue
		}
		if !received {
			return errors.Join(ErrUnsupported, err)
		}
		if err != nil || q.once {
			return err
		}
		if q.page != Processes {
			return io.ErrUnexpectedEOF
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(max(0, time.Until(start.Add(q.interval)))):
		}
	}
}
