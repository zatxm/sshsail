package sshconn

import "testing"

func TestRemoteSystemProbeClassification(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		want         RemoteSystem
	}{
		{"appliance before distribution", "kernel=Linux\nid=debian\nmarker=/etc/pve\n", SystemProxmox},
		{"appliance priority", "kernel=Linux\nmarker=/etc/pve\nmarker=/etc.defaults/VERSION", SystemSynology},
		{"quoted alias", "kernel=Linux\nid=\"mariner\"\n", SystemAzureLinux},
		{"unknown linux distribution", "kernel=Linux\nid=unknown\nkernel", SystemLinux},
		{"windows compatibility layer", "kernel=MSYS_NT-10.0\nid=arch", SystemWindows},
		{"aix", "kernel=AIX", SystemAIX},
		{"virtualization kernel", "kernel=VMkernel\nmarker=/etc/pve", SystemESXi},
		{"truncated reply", "unrecognized\nkernel\n", SystemUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyProbe(tc.output); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPersistedRemoteSystemNames(t *testing.T) {
	for system := SystemLinux; system <= SystemAIX; system++ {
		if got := ParseRemoteSystem(system.String()); got != system {
			t.Errorf("persisted %d as %q, read back %d", system, system.String(), got)
		}
	}
	if ParseRemoteSystem(" MacOS ") != SystemDarwin {
		t.Error("legacy macOS preference did not map to Darwin")
	}
}
