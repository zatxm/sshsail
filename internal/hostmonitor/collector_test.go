package hostmonitor

import (
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

const firstFrame = `=basic
cpu 100 0 20 500 10 0 0 0 50 0
cpu0 100 0 20 500 10 0 0 0 50 0
MemTotal: 64000 kB
MemAvailable: 32000 kB
net eth0: 4000 2000
uptime 100
load 0.01 0.03 0.07
=diskio
8:1 10 20
=disk
Filesystem 1024-blocks Used Available Capacity Mounted on
/dev/sda1 1000 200 750 21% /
/dev/sda2 1000 400 550 42% /name with spaces
=mounts
36 35 8:1 / / rw - ext4 /dev/sda1 rw
37 36 8:2 / /name\040with\040spaces rw - ext4 /dev/sda2 rw
=processes
1 30 1 20 18 server ) name
2 40 0 15 22 other
=system
6.8.0
fixture
65536
"Test Linux"
=end
`
const nextFrame = `=basic
cpu 150 0 20 550 10 0 0 0 55 0
cpu0 150 0 20 550 10 0 0 0 55 0
MemTotal: 64000 kB
MemAvailable: 32000 kB
net eth0: 6000 2100
uptime 102
=diskio
8:1 20 24
=processes
1 40 1 20 20 server ) name
2 50 0 27 22 other
=end
`

func TestMonitorSnapshotRates(t *testing.T) {
	reader := newReader(strings.NewReader(firstFrame + nextFrame))
	var c calculator
	first, err := reader.sample()
	if err != nil {
		t.Fatal(err)
	}
	before := c.update(first, "hrdp")
	next, err := reader.sample()
	if err != nil {
		t.Fatal(err)
	}
	after := c.update(next, "rp")
	if before.CPU != -1 || before.Network.Valid || after.CPU != 50 || after.Cores[0].Usage != 50 ||
		after.Network.Read != 1000 || after.Network.Write != 50 || after.Disks[0].IO.Read != 2560 || after.Disks[0].IO.Write != 1024 ||
		after.Disks[1].Mount != "/name with spaces" {
		t.Fatalf("bad rates or disk paths: %+v", after)
	}
	if after.Processes[0].CPU != 10 || after.Processes[0].RSS != 20*65536 || after.Processes[0].Name != "server ) name" ||
		after.Processes[1].CPU != -1 || after.System.Name != "Test Linux" {
		t.Fatalf("bad process rate, page size, or PID reuse: %+v", after.Processes)
	}
	if before.Processes[0].CPU != -1 || before.Processes[0].RSS != 18*65536 {
		t.Fatal("refresh changed the previous process snapshot")
	}
	c.updateProcesses(&Snapshot{}, 900)
	returned := Snapshot{Processes: []Process{{PID: 1, start: 20, ticks: 50, CPU: -1}}}
	c.updateProcesses(&returned, 1000)
	if returned.Processes[0].CPU != -1 {
		t.Fatal("reused a process counter from before an empty snapshot")
	}
}

func TestMobileWholeDisks(t *testing.T) {
	// Two mounted partitions on the first disk, a bind mount, and a mapped
	// volume on a second disk. The next sample has no new mount information.
	first := strings.Replace(firstFrame, "=disk\n", "8:0 100 100\n8:16 200 300\n=disk\n", 1)
	first = strings.Replace(first, "=mounts\n", `/dev/sda1 1000 200 750 21% /bind
/dev/sda3 300 20 280 7% /boot/efi
tmpfs 100 10 90 10% /run
/dev/mapper/data 3000 100 2900 4% /data
=mounts
50 36 8:1 / /bind rw - ext4 /dev/sda1 rw
51 36 8:3 / /boot/efi rw - vfat /dev/sda3 rw
52 36 253:0 / /data rw - ext4 /dev/mapper/data rw
=parents
8:1 8:0
8:2 8:0
8:3 8:0
253:0 8:17
8:17 8:16
=mounts
`, 1)
	next := strings.Replace(nextFrame, "=diskio\n", "=diskio\n8:0 140 108\n8:16 212 316\n", 1)
	reader := newReader(strings.NewReader(first + next))
	var c calculator
	for _, request := range []string{"hrdb", "r"} {
		raw, err := reader.sample()
		if err != nil {
			t.Fatal(err)
		}
		disks := c.update(raw, request).Disks
		if len(disks) != 2 || disks[0].Total != 2000*1024 || disks[0].Used != 600*1024 || disks[1].Total != 3000*1024 {
			t.Fatalf("wrong disk grouping: %+v", disks)
		}
		if request == "r" && (disks[0].IO.Read != 40*256 || disks[0].IO.Write != 8*256 || disks[1].IO.Read != 12*256) {
			t.Fatalf("expected whole-disk rates: %+v", disks)
		}
	}
}

func TestMonitorHardware(t *testing.T) {
	extra := "=hardware\nprocessor\tAMD Ryzen Test\narch\tx86_64\nvendor\tFixture Brand\nmodel\tFixture Board\n" +
		"disk-sectors\t1000000000\ndisk-sectors\t21289984\n=gpu\nFixture Graphics\n=end\n"
	raw, err := newReader(strings.NewReader(strings.Replace(firstFrame, "=end\n", extra, 1))).sample()
	if err != nil {
		t.Fatal(err)
	}
	h := raw.System
	if h.Processor != "AMD Ryzen Test" || h.Architecture != "x86_64" || h.Manufacturer != "Fixture Brand" || h.Model != "Fixture Board" ||
		h.DiskCapacity != 1021289984*512 || strings.Join(h.GPU, ",") != "Fixture Graphics" {
		t.Fatalf("incorrect hardware info: %+v", h)
	}
	if !strings.Contains(requestFor(Overview, true, true, false), "w") || strings.Contains(requestFor(Overview, false, true, false), "w") ||
		strings.Contains(requestFor(Processes, true, true, false), "w") {
		t.Fatal("hardware should be requested only on the first overview sample")
	}
}

func TestMonitorMountedFilesystems(t *testing.T) {
	raw, err := newReader(strings.NewReader(strings.Replace(firstFrame, "=mounts\n", `tmpfs 95744 712 95032 1% /run
tmpfs 489000 0 489000 0% /dev/shm
none 1024 0 1024 0% /run/credentials/systemd-resolved.service
/dev/loop0 64 64 0 100% /snap/example/1
tmpfs 95744 712 95032 1% /run
proc 0 0 0 - /proc
=mounts
`, 1))).sample()
	if err != nil {
		t.Fatal(err)
	}
	var c calculator
	snapshot := c.update(raw, "rd")
	var paths []string
	for _, d := range snapshot.Disks {
		paths = append(paths, d.Mount)
	}
	want := "/|/dev/shm|/name with spaces|/run|/run/credentials/systemd-resolved.service|/snap/example/1"
	if actual := strings.Join(paths, "|"); actual != want {
		t.Fatalf("unexpected mounts: %s", actual)
	}
}

func TestAuxiliaryMounts(t *testing.T) {
	for _, tt := range []struct {
		source, path string
		hide         bool
	}{
		{"overlay", "/", false}, {"/dev/mapper/data", "/data", false},
		{"/dev/sda1", "/run/media/user/disk", false}, {"/dev/sdb", "/development", false},
		{"udev", "/dev", true}, {"tmpfs", "/tmp", true}, {"tmpfs", "/run/user/1", true},
		{"/dev/sda1", "/boot", true}, {"/dev/sda1", "/boot/efi", true}, {"/dev/sda1", "/efi", true},
		{"overlay", "/var/lib/docker/overlay2/test/merged", true},
		{"/dev/sda1", "/etc/resolv.conf", true}, {"/dev/loop0", "/var/lib/snapd/snap/app/1", true},
	} {
		if auxiliaryMount(tt.source, tt.path) != tt.hide {
			t.Errorf("wrong classification for %s on %s", tt.source, tt.path)
		}
	}
}

func TestMonitorLocalStreamCancellation(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux procfs")
	}
	for _, tc := range []struct {
		name      string
		page      Page
		listeners bool
	}{
		{"overview", Overview, false},
		{"processes", Processes, false},
		{"network", Network, true},
		{"network with ports collapsed", Network, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			var snapshots []Snapshot
			err := Collect(ctx, Local, tc.page, 120*time.Millisecond, tc.listeners, func(s Snapshot) {
				snapshots = append(snapshots, s)
				if len(snapshots) == 2 {
					cancel()
				}
			})
			if !errors.Is(err, context.Canceled) || len(snapshots) != 2 {
				t.Fatalf("snapshots=%d, cancellation=%v", len(snapshots), err)
			}
			a, b := snapshots[0], snapshots[1]
			if a.Memory.Total == 0 || len(a.Cores) == 0 || b.CPU < 0 || b.Uptime <= a.Uptime {
				t.Fatal("local CPU or memory unavailable")
			}
			if (tc.page == Processes) != (len(b.Processes) > 0) || (!tc.listeners && (b.ListenersAvailable || len(b.Listeners) > 0)) {
				t.Fatal("received metrics for an inactive panel section")
			}
			if tc.page == Processes && (len(b.Interfaces) != 0 || b.Load[0] != "") {
				t.Fatal("the process page collected overview or network data")
			}
		})
	}
}

func BenchmarkMonitorSnapshot(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		r := newReader(strings.NewReader(firstFrame + nextFrame))
		var c calculator
		s, _ := r.sample()
		c.update(s, "hrdp")
		s, _ = r.sample()
		c.update(s, "rp")
	}
}

func TestMeasureOneOff(t *testing.T) {
	for page, want := range map[Page]string{Overview: "r\nrd\n", Processes: "hp\np\n"} {
		var sent strings.Builder
		s, err := Measure(t.Context(), linuxStream(func(ctx context.Context, f func(io.Writer, io.Reader) error) error {
			return f(&sent, strings.NewReader(firstFrame+nextFrame))
		}), page)
		if err != nil || sent.String() != want || s.CPU != 50 || page == Processes && s.Processes[0].RSS != 20*65536 {
			t.Fatal(sent.String(), s.CPU, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := Measure(ctx, linuxStream(func(_ context.Context, f func(io.Writer, io.Reader) error) error {
		cancel()
		return f(io.Discard, strings.NewReader(""))
	}), Overview)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
