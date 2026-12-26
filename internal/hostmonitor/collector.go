package hostmonitor

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed collect.sh
var script string

type Stream func(context.Context, func(io.Writer, io.Reader) error) error

func Command() string { return "sh -c '" + strings.ReplaceAll(script, "'", "'\"'\"'") + "'" }

func Local(ctx context.Context, exchange func(io.Writer, io.Reader) error) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer output.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = input.Close()
		_ = output.Close()
	})
	defer stop()
	err = exchange(input, output)
	_ = input.Close()
	_ = output.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Join(err, waitErr)
}

const (
	slowInterval     = 30 * time.Second
	listenerInterval = 5 * time.Second
	sampleTimeout    = 8 * time.Second
)

var ErrTimeout = errors.New("hostmonitor: snapshot timed out")

// Collect runs a request at a time on a single stream. Only a request in flight
// has a deadline. The timer between requests never wakes a paused monitor.
func Collect(parent context.Context, stream Stream, page Page, interval time.Duration, includeListeners bool, publish func(Snapshot)) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	opening := time.AfterFunc(sampleTimeout, func() { cancel(ErrTimeout) })
	defer opening.Stop()
	err := stream(ctx, func(input io.Writer, output io.Reader) error {
		opening.Stop()
		r := newReader(output)
		timer := time.NewTimer(interval)
		defer timer.Stop()
		var state calculator
		var nextSlow, nextListeners time.Time
		for {
			now := time.Now()
			refreshListeners := includeListeners && !now.Before(nextListeners)
			request := requestFor(page, nextSlow.IsZero(), !now.Before(nextSlow), refreshListeners)
			if !now.Before(nextSlow) {
				nextSlow = now.Add(slowInterval)
			}
			if page == Network && refreshListeners {
				nextListeners = now.Add(listenerInterval)
			}
			deadline := time.AfterFunc(sampleTimeout, func() { cancel(ErrTimeout) })
			_, err := io.WriteString(input, request+"\n")
			if err != nil {
				deadline.Stop()
				return err
			}
			raw, err := r.sample()
			deadline.Stop()
			if err != nil || ctx.Err() != nil {
				return errors.Join(err, ctx.Err())
			}
			publish(state.update(raw, request))
			// Pace from the last start and coalesce any missed interval.
			timer.Reset(max(0, time.Until(now.Add(interval))))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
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
	result.CPU = cpuUsage(c.previousCPU, raw.cpu, "cpu")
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
		for i := range c.disks {
			c.disks[i].device = raw.mounts[c.disks[i].Mount]
		}
		sort.SliceStable(c.disks, func(i, j int) bool {
			return c.disks[i].Mount < c.disks[j].Mount
		})
		c.disks = slices.CompactFunc(c.disks, func(a, b Disk) bool { return a.Mount == b.Mount })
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
	for i := range result.Disks {
		result.Disks[i].IO = speed(c.previousIO, raw.io, result.Disks[i].device, seconds, 512)
	}
	result.Interfaces = make([]Interface, 0, len(raw.net))
	for name := range raw.net {
		rate := speed(c.previousNet, raw.net, name, seconds, 1)
		result.Interfaces = append(result.Interfaces, Interface{Name: clean(name), Addresses: c.addresses[name], Traffic: rate})
		if name != "lo" && rate.Valid {
			result.Network.Valid = true
			result.Network.Read += rate.Read
			result.Network.Write += rate.Write
		}
	}
	slices.SortFunc(result.Interfaces, func(a, b Interface) int { return strings.Compare(a.Name, b.Name) })
	if strings.Contains(request, "p") {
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

// Measure takes just two readings over a single channel for a one-off diagnosis.
// Skip hardware, logged-in users, addresses and listeners. Only request process
// rows for a process report. Close stdin normally once both frames have arrived.
func Measure(ctx context.Context, stream Stream, page Page) (Snapshot, error) {
	requests := [2]string{"r", "rd"}
	switch page {
	case Processes:
		requests = [2]string{"hp", "p"}
	case Overview:
	default:
		return Snapshot{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	defer cancel()
	var state calculator
	var result Snapshot
	err := stream(ctx, func(input io.Writer, output io.Reader) error {
		r := newReader(output)
		for i, request := range requests {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := io.WriteString(input, request+"\n"); err != nil {
				return err
			}
			raw, err := r.sample()
			if err != nil {
				return err
			}
			result = state.update(raw, request)
			if i == 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
				}
			}
		}
		return nil
	})
	if ctx.Err() != nil {
		return Snapshot{}, ctx.Err()
	}
	if err != nil {
		return Snapshot{}, err
	}
	return result, nil
}
