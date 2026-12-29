package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"

	"github.com/zatxm/sshsail/internal/hostmonitor"
)

func diagnosticMetrics(ctx context.Context, stream hostmonitor.Stream, name string) (string, error) {
	page := hostmonitor.Overview
	if name == "top_processes" {
		page = hostmonitor.Processes
	}
	s, err := hostmonitor.Measure(ctx, stream, page)
	switch {
	case errors.Is(err, context.Canceled):
		return "", context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return "", errors.New("获取监控数据超时")
	case errors.Is(err, hostmonitor.ErrUnsupported):
		return "", errors.New("此主机暂不支持监控")
	case err != nil:
		return "", errors.New("无法获取监控数据")
	}
	return metricsReport(s, page)
}

// Only send aggregate numbers, or the bounded process summary explicitly requested.
// Never marshal the full monitor snapshot (accounts, addresses and mount names).
func metricsReport(s hostmonitor.Snapshot, page hostmonitor.Page) (string, error) {
	report := map[string]any{"logicalCPUs": s.CPUCount(), "memoryBytes": s.Memory.Total, "availableBytes": s.Memory.Available}
	if s.CPU >= 0 {
		report["cpuPercent"] = math.Round(s.CPU*100) / 100
	}
	if page == hostmonitor.Processes {
		if len(s.Processes) == 0 {
			return "", errors.New("无法获取进程信息")
		}
		report["processCountSampled"] = len(s.Processes)
		report["truncated"] = s.ProcessLimit
		report["topByCPU"] = topProcesses(s.Processes, true)
		report["topByRSS"] = topProcesses(s.Processes, false)
	} else {
		if s.Uptime >= 0 {
			report["uptimeSeconds"] = int64(s.Uptime)
		}
		var load []float64
		for _, value := range s.Load {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				break
			}
			load = append(load, n)
		}
		if len(load) == 3 {
			report["load1_5_15"] = load
		}
		if s.Network.Valid {
			report["rxBytesPerSecond"] = math.Round(s.Network.Read)
			report["txBytesPerSecond"] = math.Round(s.Network.Write)
		}
		for _, d := range s.Disks {
			if d.Mount == "/" || d.SystemVolume {
				report["rootBytes"] = d.Total
				report["rootUsedBytes"] = d.Used
				report["rootAvailableBytes"] = d.Available
				if d.IO.Valid {
					report["rootReadBytesPerSecond"] = math.Round(d.IO.Read)
					report["rootWriteBytesPerSecond"] = math.Round(d.IO.Write)
				}
				break
			}
		}
	}
	b, err := json.Marshal(report)
	return string(b), err
}

type processUsage struct {
	PID        int
	Name       string
	CPUPercent *float64 `json:",omitempty"`
	RSSBytes   uint64
}

func topProcesses(rows []hostmonitor.Process, cpu bool) []processUsage {
	// Keep only five entries, even on a host with thousands of processes.
	best := make([]hostmonitor.Process, 0, 6)
	order := func(a, b hostmonitor.Process) int {
		if cpu {
			return cmp.Or(cmp.Compare(b.CPU, a.CPU), cmp.Compare(a.PID, b.PID))
		}
		return cmp.Or(cmp.Compare(b.RSS, a.RSS), cmp.Compare(a.PID, b.PID))
	}
	for _, row := range rows {
		if cpu && row.CPU <= 0 || !cpu && row.RSS == 0 {
			continue
		}
		i, _ := slices.BinarySearchFunc(best, row, order)
		if i < 5 {
			best = slices.Insert(best, i, row)
			best = best[:min(5, len(best))]
		}
	}
	out := make([]processUsage, 0, len(best))
	for _, p := range best {
		name := redactSensitive(p.Name)
		if !reviewable(name, 128, false) {
			name = "…"
		}
		item := processUsage{PID: p.PID, Name: name, RSSBytes: p.RSS}
		if p.CPU >= 0 {
			item.CPUPercent = new(math.Round(p.CPU*100) / 100)
		}
		out = append(out, item)
	}
	return out
}
