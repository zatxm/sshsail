package hostmonitor

import (
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

type query struct {
	page            Page
	interval        time.Duration
	listeners, once bool
	wholeDisks      bool
}

type Stream func(context.Context, query, func(Snapshot)) error
type pipes func(context.Context, func(io.Writer, io.Reader) error) error

func Collect(ctx context.Context, stream Stream, page Page, interval time.Duration, listeners bool, publish func(Snapshot)) error {
	return stream(ctx, query{page: page, interval: interval, listeners: listeners}, publish)
}

func CollectMobileOverview(ctx context.Context, stream Stream, interval time.Duration, publish func(Snapshot)) error {
	return stream(ctx, query{page: Overview, interval: interval, wholeDisks: true}, publish)
}

// Measure requests only the fields used by one diagnostic report.
func Measure(ctx context.Context, stream Stream, page Page) (Snapshot, error) {
	if page != Overview && page != Processes {
		return Snapshot{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	defer cancel()
	var result Snapshot
	err := stream(ctx, query{page: page, interval: time.Second, once: true}, func(s Snapshot) { result = s })
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	return result, err
}

const (
	slowInterval     = 30 * time.Second
	listenerInterval = 5 * time.Second
	sampleTimeout    = 8 * time.Second
)

var ErrTimeout = errors.New("hostmonitor: snapshot timed out")

// collectShell runs a request at a time on a single stream. Only a request in flight
// has a deadline. The timer between requests never wakes a paused monitor.
func collectShell(parent context.Context, stream pipes, q query, mac bool, publish func(Snapshot)) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	opening := time.AfterFunc(sampleTimeout, func() { cancel(ErrTimeout) })
	defer opening.Stop()
	err := stream(ctx, func(input io.Writer, output io.Reader) error {
		opening.Stop()
		r := newReader(output)
		return poll(ctx, cancel, q, publish, func(request string) (sample, error) {
			if _, err := io.WriteString(input, request+"\n"); err != nil {
				return sample{}, err
			}
			if mac {
				s, err := r.macSample()
				if err == nil && s.Memory.Total == 0 {
					return s, errInvalidSample
				}
				return s, err
			}
			return r.sample()
		})
	})
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

func requestFor(page Page, first, slow, listeners bool) string {
	var request strings.Builder
	if first {
		request.WriteByte('h')
		if page == Overview {
			request.WriteByte('w')
		}
	}
	switch page {
	case Overview:
		request.WriteByte('r')
		if slow {
			request.WriteString("du")
		}
	case Processes:
		request.WriteByte('p')
	case Network:
		if slow {
			request.WriteByte('i')
		}
		if listeners {
			request.WriteByte('n')
		}
	}
	return request.String()
}

func poll(ctx context.Context, cancel context.CancelCauseFunc, q query, publish func(Snapshot), read func(string) (sample, error)) error {
	page, interval, includeListeners := q.page, q.interval, q.listeners
	timer := time.NewTimer(interval)
	defer timer.Stop()
	var state calculator
	var nextSlow, nextListeners time.Time
	for i := 0; ; i++ {
		now := time.Now()
		refreshListeners := includeListeners && !now.Before(nextListeners)
		request := requestFor(page, nextSlow.IsZero(), !now.Before(nextSlow), refreshListeners)
		if !now.Before(nextSlow) {
			if q.wholeDisks {
				request += "b"
			}
			nextSlow = now.Add(slowInterval)
		}
		if page == Network && refreshListeners {
			nextListeners = now.Add(listenerInterval)
		}
		if q.once {
			if page == Processes {
				request = [2]string{"hp", "p"}[i]
			} else {
				request = [2]string{"r", "rd"}[i]
			}
		}
		deadline := time.AfterFunc(sampleTimeout, func() { cancel(ErrTimeout) })
		raw, err := read(request)
		deadline.Stop()
		if err != nil || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		if raw.mac && i == 0 {
			raw.CPU = -1
		}
		snapshot := state.update(raw, request)
		if !q.once || i == 1 {
			publish(snapshot)
		}
		if q.once && i == 1 {
			return nil
		}
		// Pace from the last start and coalesce any missed interval.
		timer.Reset(max(0, time.Until(now.Add(interval))))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type calculator struct {
	previousCPU, previousNet, previousIO map[string]counts
	previousProcesses                    map[int]processCounter
	uptime                               float64
	ready                                bool
	system                               System
	pageSize                             uint64
	disks                                []Disk
	addresses                            map[string]string
	listeners                            []Listener
	listenersAvailable                   bool
	users                                []string
}

type processCounter struct{ start, ticks uint64 }

// The collapsed disk list and main IO chart both use the first volume.
func compareDisks(a, b Disk) int {
	if a.SystemVolume != b.SystemVolume {
		if a.SystemVolume {
			return -1
		}
		return 1
	}
	return strings.Compare(a.Mount, b.Mount)
}

// Count mounted space once per filesystem. IO is sampled on the parent
// device itself, so partition and whole-device counters never overlap.
func (s *sample) groupDisks(disks []Disk) []Disk {
	seen := make(map[string]bool)
	index := make(map[string]int)
	out := disks[:0]
	for _, d := range disks {
		if d.Total == 0 || auxiliaryMount(d.device, d.Mount) {
			continue
		}
		id := d.device
		if dev := s.mounts[d.Mount]; !s.mac && dev != "" {
			id = dev
		}
		filesystem := id
		if s.mac && strings.HasPrefix(id, "/dev/disk") {
			// APFS volumes and snapshots share their container's free space.
			base, _, _ := strings.Cut(strings.TrimPrefix(id, "/dev/disk"), "s")
			id = "/dev/disk" + base
			if s.parents[id] != "" {
				filesystem = id
				d.Used = d.Total - min(d.Total, d.Available)
			}
		}
		if seen[filesystem] {
			continue
		}
		seen[filesystem] = true
		// Bound the traversal even for cyclic or malformed remote input.
		for depth := 0; depth < 16 && s.parents[id] != ""; depth++ {
			id = s.parents[id]
		}
		if i, ok := index[id]; ok {
			out[i].Total += d.Total
			out[i].Used += d.Used
			out[i].Available += d.Available
			continue
		}
		index[id] = len(out)
		d.device = id
		if s.mac && d.Mount == "/" {
			d.device = "root"
		}
		out = append(out, d)
	}
	return out
}

func (c *calculator) update(raw sample, request string) Snapshot {
	result := raw.Snapshot
	if strings.Contains(request, "h") {
		c.system, c.pageSize = raw.System, raw.pageSize
		if c.pageSize == 0 || c.pageSize > 1<<20 {
			c.pageSize = 4096
		}
	}
	if result.Memory.Available == 0 {
		result.Memory.Available = min(result.Memory.Total, result.Memory.Free+result.Memory.Buffers+result.Memory.Cached+raw.reclaimable)
	}
	seconds := raw.Uptime - c.uptime
	if !c.ready || seconds <= 0 {
		seconds = 0
	}
	if raw.cpu != nil {
		result.CPU = cpuUsage(c.previousCPU, raw.cpu, "cpu")
	}
	result.Cores = make([]CPU, 0, max(0, len(raw.cpu)-1))
	for name := range raw.cpu {
		if name != "cpu" {
			id, _ := strconv.Atoi(name[3:])
			result.Cores = append(result.Cores, CPU{ID: id, Usage: cpuUsage(c.previousCPU, raw.cpu, name)})
		}
	}
	slices.SortFunc(result.Cores, func(a, b CPU) int { return a.ID - b.ID })
	if strings.Contains(request, "d") {
		c.disks = raw.Disks
		slices.SortStableFunc(c.disks, compareDisks)
		c.disks = slices.CompactFunc(c.disks, func(a, b Disk) bool { return a.Mount == b.Mount })
		if strings.Contains(request, "b") {
			c.disks = raw.groupDisks(c.disks)
		} else {
			for i := range c.disks {
				c.disks[i].device = raw.mounts[c.disks[i].Mount]
			}
		}
	}
	if strings.Contains(request, "u") {
		c.users = raw.Users
		slices.Sort(c.users)
		c.users = slices.Compact(c.users)
	}
	if strings.Contains(request, "i") {
		c.addresses = raw.addresses
	}
	if strings.Contains(request, "n") {
		c.listeners, c.listenersAvailable = raw.Listeners, raw.ListenersAvailable
	}
	result.Disks = slices.Clone(c.disks)
	sectorSize := float64(512)
	if raw.mac {
		sectorSize = 1
	}
	for i := range result.Disks {
		result.Disks[i].IO = speed(c.previousIO, raw.io, result.Disks[i].device, seconds, sectorSize)
	}
	result.Interfaces = make([]Interface, 0, len(raw.net))
	for name := range raw.net {
		rate := speed(c.previousNet, raw.net, name, seconds, 1)
		result.Interfaces = append(result.Interfaces, Interface{Name: clean(name), Addresses: c.addresses[name], Traffic: rate})
		if name != "lo" && name != "lo0" && rate.Valid {
			result.Network.Valid = true
			result.Network.Read += rate.Read
			result.Network.Write += rate.Write
		}
	}
	slices.SortFunc(result.Interfaces, func(a, b Interface) int { return strings.Compare(a.Name, b.Name) })
	if !raw.mac && strings.Contains(request, "p") {
		c.updateProcesses(&result, raw.cpu["cpu"].first)
	}
	result.System, result.Listeners, result.ListenersAvailable, result.Users = c.system, c.listeners, c.listenersAvailable, c.users
	c.uptime, c.ready = raw.Uptime, true
	c.previousCPU, c.previousNet, c.previousIO = raw.cpu, raw.net, raw.io
	return result
}

func (c *calculator) updateProcesses(result *Snapshot, total uint64) {
	previous := c.previousCPU["cpu"].first
	for i := range result.Processes {
		p := &result.Processes[i]
		p.RSS *= c.pageSize
		if old, ok := c.previousProcesses[p.PID]; ok && old.start == p.start && p.ticks >= old.ticks && total > previous {
			p.CPU = float64(p.ticks-old.ticks) * 100 * float64(max(1, len(result.Cores))) / float64(total-previous)
		}
	}
	if c.previousProcesses == nil || len(result.Processes)*2 < len(c.previousProcesses) {
		c.previousProcesses = make(map[int]processCounter, len(result.Processes))
	} else {
		clear(c.previousProcesses)
	}
	for _, p := range result.Processes {
		c.previousProcesses[p.PID] = processCounter{p.start, p.ticks}
	}
}

func cpuUsage(old, next map[string]counts, key string) float64 {
	before, seen := old[key]
	after := next[key]
	if !seen || after.first <= before.first || after.second < before.second {
		return -1
	}
	total := after.first - before.first
	idle := min(total, after.second-before.second)
	return float64(total-idle) * 100 / float64(total)
}

func speed(old, next map[string]counts, name string, seconds, factor float64) Transfer {
	before, existed := old[name]
	after, present := next[name]
	if !existed || !present || seconds <= 0 || after.first < before.first || after.second < before.second {
		return Transfer{}
	}
	return Transfer{Read: float64(after.first-before.first) * factor / seconds, Write: float64(after.second-before.second) * factor / seconds, Valid: true}
}
