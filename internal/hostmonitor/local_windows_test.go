package hostmonitor

import (
	"net"
	"os"
	"slices"
	"strconv"
	"testing"
)

func TestWindowsNativeInventory(t *testing.T) {
	socket, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	want := Listener{"tcp", socket.Addr().String(), "PID " + strconv.Itoa(os.Getpid())}
	if rows, ok := windowsListeners(); !ok || !slices.Contains(rows, want) {
		t.Fatal("local listener not found")
	}
	s, err := Measure(t.Context(), Local, Processes)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(s.Processes, func(p Process) bool {
		return p.PID == os.Getpid() && p.Name != "" && p.RSS > 0 && p.CPU >= 0
	}) {
		t.Fatal("test process not found")
	}
	s, err = Measure(t.Context(), Local, Overview)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Disks) == 0 || !s.Disks[0].SystemVolume || s.Disks[0].Total == 0 {
		t.Fatal("system volume missing")
	}
}
