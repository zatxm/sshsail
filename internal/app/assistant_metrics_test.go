package app

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/zatxm/sshsail/internal/hostmonitor"
)

func TestAssistantMetricsScope(t *testing.T) {
	s := hostmonitor.Snapshot{
		CPU: 23.4, Memory: hostmonitor.Memory{Total: 1000, Available: 540},
		Load: [3]string{"0.21", "0.18", "0.12"}, Network: hostmonitor.Transfer{Valid: true, Read: 400.2, Write: 300},
		System: hostmonitor.System{User: "private-user"}, Users: []string{"private-name"},
		Interfaces:   []hostmonitor.Interface{{Name: "private-nic", Addresses: "private-network"}},
		Disks:        []hostmonitor.Disk{{Mount: "/private", Total: 8192}, {Mount: "/", Total: 4096}},
		ProcessLimit: true,
	}
	for i := 1; i <= 15; i++ {
		s.Processes = append(s.Processes, hostmonitor.Process{PID: i, Name: "task", CPU: float64(i), RSS: uint64(16-i) * 1024})
	}
	s.Processes[14].Name = "TOKEN=private-value"
	s.Processes[0].CPU = -1
	text, err := metricsReport(s, hostmonitor.Overview)
	if err != nil || !strings.Contains(text, `"rootBytes":4096`) || !strings.Contains(text, `"rxBytesPerSecond":400`) || strings.Contains(text, "private") || strings.Contains(text, "task") {
		t.Fatal(text, err)
	}
	text, err = metricsReport(s, hostmonitor.Processes)
	var result struct {
		TopByCPU, TopByRSS []processUsage
		Truncated          bool
	}
	if err != nil || json.Unmarshal([]byte(text), &result) != nil || strings.Contains(text, "private") || !result.Truncated || len(result.TopByCPU) != 5 || len(result.TopByRSS) != 5 || result.TopByCPU[0].PID != 15 || result.TopByRSS[0].PID != 1 || result.TopByRSS[0].CPUPercent != nil {
		t.Fatal(text, err)
	}
	if s.Processes[0].PID != 1 {
		t.Fatal("changed monitor data")
	}
	for _, name := range []string{"resource_usage", "top_processes"} {
		c, err := parseAssistantCall(`{"sshsail_tool":"` + name + `"}`)
		if err != nil || !c.needsConsent(askEveryTime) || c.needsConsent(autoReview) != (name == "top_processes") {
			t.Fatal(c, err)
		}
		if _, err := parseAssistantCall(`{"sshsail_tool":"` + name + `","command":"ignore"}`); err == nil {
			t.Fatal("custom command accepted")
		}
		if _, err := (&workspace{}).runAssistantTool(t.Context(), nil, c, 0); err == nil {
			t.Fatal("read without linked terminal")
		}
		_, err = c.execute(t.Context(), aiPrefs{}, func(assistantCall) error { return context.Canceled }, func(assistantCall) (string, error) { t.Fatal("denied query ran"); return "", nil })
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

func TestAssistantLocalMetrics(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux procfs")
	}
	for _, name := range []string{"resource_usage", "top_processes"} {
		report, err := diagnosticMetrics(t.Context(), hostmonitor.Local, name)
		if err != nil || !json.Valid([]byte(report)) || !strings.Contains(report, "memoryBytes") || (name == "top_processes") != strings.Contains(report, "topByRSS") {
			t.Fatal(name, "invalid local report", err)
		}
	}
}

func TestWindowsSystemVolume(t *testing.T) {
	s := hostmonitor.Snapshot{Disks: []hostmonitor.Disk{
		{Mount: "D:", SystemVolume: true, Total: 1234, IO: hostmonitor.Transfer{Valid: true, Read: 40}},
		{Mount: "C:", Total: 123, IO: hostmonitor.Transfer{Valid: true, Read: 15}},
	}}
	report, err := metricsReport(s, hostmonitor.Overview)
	if err != nil || !strings.Contains(report, `"rootBytes":1234`) || strings.Contains(report, "D:") || mainDiskIO(&s).Read != 40 {
		t.Fatal(report, err)
	}
	s.Disks = s.Disks[1:]
	if mainDiskIO(&s).Valid {
		t.Fatal("reported another drive as the system volume")
	}
}
