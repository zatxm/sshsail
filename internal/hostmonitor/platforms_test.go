package hostmonitor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const winBase = `"(PDH-CSV 4.0)","\\PC\Processor(_Total)\% Processor Time","\\PC\Processor(0)\% Processor Time","\\PC\Memory\Available Bytes","\\PC\NUMA Node Memory(0)\Total MBytes","\\PC\NUMA Node Memory(_Total)\Total MBytes","\\PC\System\System Up Time"`
const winValues = `"12/29/2026 10:30:20.111","12,5","12.5","1048576","8192","8192","921.15"`

func TestTypeperfOverview(t *testing.T) {
	const frames = winBase + `,"\\PC\LogicalDisk(C:)\% Free Space","\\PC\LogicalDisk(C:)\Free Megabytes","\\PC\LogicalDisk(D:)\Free Megabytes","\\PC\LogicalDisk(D:)\% Free Space","\\PC\LogicalDisk(D:)\Disk Write Bytes/sec","\\PC\LogicalDisk(D:)\Disk Read Bytes/sec","\\PC\Network Interface(Eth [R])\Bytes Received/sec","\\PC\Network Interface(Eth [R])\Bytes Sent/sec"` + "\r\n" + winValues + `,"50","50","2048","25","200","400","60","70"` + "\r\n"
	var snapshot Snapshot
	run := func(ctx context.Context, args []string, read func(io.Reader) error) error {
		switch args[0] {
		case "cmd.exe":
			return read(strings.NewReader("\"D:\"\r\n"))
		case "typeperf.exe":
			if !slices.Contains(args, "-sc") || strings.Contains(windowsCommand(args), "Process(*)") {
				t.Fatal(args)
			}
			return read(strings.NewReader(frames + "Exiting...\r\n"))
		case "reg.exe":
			return nil
		default:
			t.Fatalf("unrequested diagnostic command %v", args)
			return nil
		}
	}
	err := collectWindows(t.Context(), query{page: Overview, once: true, interval: time.Second}, func(s Snapshot) { snapshot = s }, run)
	if err != nil || snapshot.CPU != 12.5 || snapshot.CPUCount() != 1 || snapshot.Memory.Total != 8192<<20 || snapshot.Memory.Available != 1048576 || snapshot.Network.Read != 60 || snapshot.Network.Write != 70 || len(snapshot.Disks) != 2 {
		t.Fatal(err, snapshot)
	}
	d := snapshot.Disks[0]
	if d.Mount != "D:" || !d.SystemVolume || d.Total != 8192<<20 || d.Used != 6144<<20 || d.IO.Read != 400 || d.IO.Write != 200 {
		t.Fatal(d)
	}
	physical := strings.Replace(frames, "\r\n", `,"\\PC\PhysicalDisk(0 C: D:)\Disk Read Bytes/sec","\\PC\PhysicalDisk(0 C: D:)\Disk Write Bytes/sec"`+"\r\n", 1)
	physical = strings.TrimSpace(physical) + `,"900","700"`
	counters := append(countersFor(Overview), perfDiskRead, perfDiskWrite)
	err = readPerf(strings.NewReader(physical), nil, counters, nil, "D:", func(s Snapshot) { snapshot = s })
	if err != nil || len(snapshot.Disks) != 1 || snapshot.Disks[0].Total != 8292<<20 ||
		snapshot.Disks[0].IO.Read != 900 || snapshot.Disks[0].IO.Write != 700 {
		t.Fatal(err, snapshot.Disks)
	}
}

func TestTypeperfProcesses(t *testing.T) {
	const frames = winBase + `,"\\PC\Process(a#1)\Working Set","\\PC\Process(a)\ID Process","\\PC\Process(a#1)\% Processor Time","\\PC\Process(a#1)\ID Process","\\PC\Process(a)\Working Set","\\PC\Process(_Total)\ID Process"` + "\n" + winValues + `,"600","5","117.0","123","45","9"`
	count := 0
	err := readPerf(strings.NewReader(frames), nil, countersFor(Processes), nil, "", func(s Snapshot) {
		count++
		if len(s.Processes) != 2 || s.Processes[0].PID != 5 || s.Processes[1].PID != 123 || s.Processes[1].Name != "a" || s.Processes[1].CPU != 117 || s.Processes[1].RSS != 600 {
			t.Fatal(s.Processes)
		}
	})
	if err != nil || count != 1 {
		t.Fatal(err, count)
	}
	if _, err = perfSample(nil, []string{"invalid"}, ""); err == nil {
		t.Fatal("accepted truncated frame")
	}
}

func TestTypeperfNetworkCancel(t *testing.T) {
	for _, open := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		n, ports := 0, 0
		err := collectWindows(ctx, query{page: Network, listeners: open, interval: 30 * time.Second}, func(s Snapshot) {
			n++
			if open && (len(s.Listeners) != 2 || s.Listeners[0].Process != "PID 14") {
				t.Fatal(s.Listeners)
			}
			if n == 2 {
				cancel()
			}
		}, func(ctx context.Context, args []string, read func(io.Reader) error) error {
			switch args[0] {
			case "reg.exe":
				return nil
			case "netstat.exe":
				ports++
				return read(strings.NewReader("TCP [::]:22 [::]:0 LISTENING 14\nTCP 1:22 2:500 ESTABLISHED 8\nUDP 0.0.0.0:53 *:* 15"))
			case "typeperf.exe":
				if strings.Contains(windowsCommand(args), "LogicalDisk") || slices.Contains(args, "-sc") {
					t.Fatal(args)
				}
				return read(strings.NewReader(winBase + "\n" + winValues + "\n" + winValues + "\n"))
			default:
				t.Fatal(args)
				return nil
			}
		})
		if n != 2 || (ports == 1) != open || !errors.Is(err, context.Canceled) {
			t.Fatal(n, ports, err)
		}
	}
}

func TestTypeperfLanguage(t *testing.T) {
	counters := countersFor(Overview)
	tr := counterTranslations("Counter REG_MULTI_SZ 1|Processor|2|% Processor Time|3|System", "Counter REG_MULTI_SZ 1|处理器|2|处理器时间百分比|3|bad&echo", counters)
	args := typeperfArgs(query{page: Overview, interval: 2 * time.Second}, counters, tr)
	cmd := windowsCommand(args)
	if !strings.Contains(cmd, `"\处理器(*)\处理器时间百分比"`) || strings.Contains(cmd, "bad&") || args[4] != "2" {
		t.Fatal(cmd)
	}
	hdr := perfHeader([]string{`\\PC\处理器(1)\处理器时间百分比`}, counters, tr)
	if hdr[0].counter != perfCPU || hdr[0].instance != "1" {
		t.Fatal(hdr)
	}
}

func TestMacFrame(t *testing.T) {
	frame := func(ts, n int) sample {
		raw := fmt.Sprintf(`cpu CPU usage: 12.4%% user, 4.6%% sys, 83.0%% idle
cores 8
elapsed %d 200
total 17179869184
page 16384
free 100
inactive 24
speculative 4
load 0.90 1.30 0.7
addr en0 192.0.2.2
net en0 %d 100
io | "Statistics" = {"Bytes (Read)"=%d,"Bytes (Write)"=65}
disk /dev/disk3s1s1 5000 50 3000 2%% /
disk /dev/disk3s6 5000 800 3000 21%% /System/Volumes/Data
disk /dev/disk5s1 4000 900 3100 20%% /Volumes/My Drive
proc 200    180.1   4096 App Name
listen tcp ::1.80
ports
=end
`, ts, n, n)
		s, e := newReader(strings.NewReader(raw)).macSample()
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	var c calculator
	c.update(frame(1000, 40), "hrdi")
	s := c.update(frame(1002, 240), "rpn")
	if s.CPU != 17 || s.CPUCount() != 8 || len(s.Cores) != 0 || s.Memory.Available != 128*16384 || s.Network.Read != 100 || s.Interfaces[0].Addresses != "192.0.2.2" {
		t.Fatal(s)
	}
	if len(s.Disks) != 2 || s.Disks[0].IO.Read != 100 || s.Disks[0].Used != 2000*1024 || s.Disks[1].Mount != "/Volumes/My Drive" {
		t.Fatal(s.Disks)
	}
	mac := frame(1000, 40)
	shared, _ := parseDisk("/dev/disk3s7 5000 100 3000 4% /Volumes/Shared")
	mac.Disks = append(mac.Disks, shared)
	mac.addParent("/dev/disk3 /dev/disk0")
	mac.addParent("/dev/disk5 /dev/disk0")
	var mobile calculator
	grouped := mobile.update(mac, "hrdb")
	if len(grouped.Disks) != 1 || grouped.Disks[0].Total != 9000*1024 {
		t.Fatalf("shared APFS space counted twice: %+v", grouped.Disks)
	}
	if s.Processes[0].RSS != 4096*1024 || s.Processes[0].CPU != 180.1 || s.Processes[0].Name != "App Name" || s.Listeners[0].Address != "[::1]:80" {
		t.Fatal(s)
	}
	a, b := macCPU([]uint32{3, 1, 2, 1, 4, 5, 6, 0}), macCPU([]uint32{5, 3, 6, 1, 4, 6, 7, 0})
	if cpuUsage(a, b, "cpu") != 50 || cpuUsage(a, b, "cpu1") != 50 {
		t.Fatal(a, b)
	}
}

func TestMacMonitorShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	// Exercise the actual shell pipeline with a simulated Darwin command set.
	fake := `uname(){ echo Darwin; }
sysctl(){ case "$2" in kern.boottime) echo '{ sec = 100, usec = 0 }';; hw.logicalcpu) echo 4;; *) echo 40960000;; esac; }
top(){ printf 'CPU usage: 90%% user, 1%% sys, 9%% idle\nCPU usage: 2%% user, 1%% sys, 97%% idle\n'; }
vm_stat(){ printf 'Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 12.\nPages inactive: 11.\n'; }
netstat(){ echo 'en0 1500 <Link#1> 00:00 15 0 124 23 0 500'; }
`
	cmd := exec.CommandContext(t.Context(), "sh", "-c", fake+macScript)
	cmd.Stdin = strings.NewReader("h\n\n")
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s", err, data)
	}
	r := newReader(strings.NewReader(string(data)))
	for _, cpu := range []float64{91, 3} {
		s, e := r.macSample()
		if e != nil || s.CPU != cpu || s.Memory.Available != 23*4096 || s.net["en0"].second != 500 || s.LogicalCPUs != 4 {
			t.Fatalf("%v %+v %s", e, s, data)
		}
	}
}

func TestLocalDesktopSampling(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("requires native Windows or macOS")
	}
	if runtime.GOOS == "windows" {
		// The local collector must also work without any command-line tools.
		t.Setenv("PATH", t.TempDir())
	}
	for _, p := range []Page{Overview, Network, Processes} {
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		err := Collect(ctx, Local, p, time.Second, true, func(s Snapshot) {
			if s.Memory.Total == 0 || s.CPUCount() == 0 || p == Processes && len(s.Processes) == 0 {
				t.Errorf("invalid page %v", p)
			}
			if s.CPU >= 0 {
				cancel()
			}
		})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("page %v: %v", p, err)
		}
	}
}

func TestWindowsAddresses(t *testing.T) {
	data := "Ethernet:\n  Description . . : Ethernet (R)\n  IPv4 Address . : 192.0.2.1(Preferred)\n  Servers : 192.0.2.5\n\n无线局域网:\n   描述 . . : 中文网卡\n   IPv6 地址 : 2001:db8::f\n"
	addresses := winAddresses(data, []Interface{{Name: "Ethernet [R]"}, {Name: "中文网卡"}})
	if addresses["Ethernet [R]"] != "192.0.2.1" || addresses["中文网卡"] != "2001:db8::f" {
		t.Fatal(addresses)
	}
}

func TestNativeWindowsRates(t *testing.T) {
	var c calculator
	for i := uint64(1); i <= 2; i++ {
		raw := sample{pageSize: 1, cpu: windowsCPU([]processorTimes{
			{idle: 80 * i, kernel: 90 * i, user: 10 * i},
			{idle: 20 * i, kernel: 30 * i, user: 70 * i},
		})}
		raw.Disks = []Disk{{Mount: "C:"}, {Mount: "D:", SystemVolume: true}}
		raw.Processes = []Process{
			{Name: "app.exe", PID: 42, RSS: 8192, CPU: -1, start: 1, ticks: i * 40},
			{Name: "app.exe", PID: 43, CPU: -1, start: i, ticks: i * 20},
		}
		s := c.update(raw, "hdp")
		if s.Disks[0].Mount != "D:" || s.Processes[0].RSS != 8192 || s.Processes[1].CPU != -1 {
			t.Fatal(s)
		}
		if i == 1 && s.CPU != -1 || i == 2 && (s.CPU != 50 || s.Cores[0].Usage != 20 || s.Cores[1].Usage != 80 || s.Processes[0].CPU != 40) {
			t.Fatal(s)
		}
	}
}

func TestNativeWindowsListenerTables(t *testing.T) {
	for _, tc := range []struct {
		proto string
		ipv6  bool
		row   []byte
		want  string
	}{
		{"tcp", false, []byte{2, 0, 0, 0, 127, 0, 0, 1, 0x1f, 0x90, 20: 123, 23: 0}, "127.0.0.1:8080"},
		{"udp", false, []byte{0, 0, 0, 0, 0, 53, 8: 123, 11: 0}, "0.0.0.0:53"},
		{"tcp", true, []byte{15: 1, 21: 22, 48: 2, 52: 123, 55: 0}, "[::1]:22"},
		{"udp", true, []byte{0xfe, 0x80, 15: 1, 19: 5, 21: 53, 24: 123, 27: 0}, "[fe80::1%5]:53"},
	} {
		table := append([]byte{1, 0, 0, 0}, tc.row...)
		got, ok := appendWindowsListeners(nil, table, tc.proto, tc.ipv6)
		if !ok || len(got) != 1 || got[0] != (Listener{tc.proto, tc.want, "PID 123"}) {
			t.Fatal(tc.want, got, ok)
		}
		if _, ok = appendWindowsListeners(nil, table[:len(table)-1], tc.proto, tc.ipv6); ok {
			t.Fatal("accepted truncated table", tc.want)
		}
	}
}
