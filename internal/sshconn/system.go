package sshconn

import (
	"context"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

type RemoteSystem uint8

const (
	SystemUnknown RemoteSystem = iota
	SystemLinux
	SystemUbuntu
	SystemWindows
	SystemDarwin
	SystemDebian
	SystemFedora
	SystemAlpine
	SystemArch
	SystemCentOS
	SystemRedHat
	SystemRocky
	SystemAlma
	SystemOpenSUSE
	SystemKali
	SystemMint
	SystemRaspberryPi
	SystemFreeBSD
	SystemNixOS
	SystemGentoo
	SystemManjaro
	SystemSynology
	SystemQNAP
	SystemFnOS
	SystemTrueNAS
	SystemUnraid
	SystemOpenMediaVault
	SystemProxmox
	SystemOpenWrt
	SystemDeepin
	SystemUOS
	SystemKylin
	SystemPopOS
	SystemZorin
	SystemElementary
	SystemVoid
	SystemSlackware
	SystemAnolis
	SystemTencentOS
	SystemAmazonLinux
	SystemAzureLinux
	SystemOracleLinux
	SystemAlibabaCloudLinux
	SystemESXi
	SystemAIX
)

var systemLabels = [...]string{
	"", "linux", "ubuntu", "windows", "darwin", "debian", "fedora", "alpine", "arch",
	"centos", "rhel", "rocky", "almalinux", "opensuse", "kali", "linuxmint", "raspbian",
	"freebsd", "nixos", "gentoo", "manjaro", "synology", "qnap", "fnos", "truenas",
	"unraid", "openmediavault", "proxmox", "openwrt", "deepin", "uos", "kylin", "popos",
	"zorin", "elementary", "void", "slackware", "anolis", "tencentos", "amazonlinux",
	"azurelinux", "oraclelinux", "alibabacloudlinux", "esxi", "aix",
}

var savedSystems = func() map[string]RemoteSystem {
	index := make(map[string]RemoteSystem, len(systemLabels))
	for id, label := range systemLabels {
		index[label] = RemoteSystem(id)
	}
	index["macos"] = SystemDarwin
	return index
}()

func (s RemoteSystem) String() string {
	if int(s) >= len(systemLabels) {
		return ""
	}
	return systemLabels[s]
}

func (s RemoteSystem) IsLinux() bool {
	switch s {
	case SystemUnknown, SystemWindows, SystemDarwin, SystemFreeBSD, SystemESXi, SystemAIX:
		return false
	default:
		return s <= SystemAIX
	}
}

func ParseRemoteSystem(value string) RemoteSystem {
	return savedSystems[strings.ToLower(strings.TrimSpace(value))]
}

var applianceIDs = [...]struct {
	file   string
	system RemoteSystem
}{
	{"/etc.defaults/VERSION", SystemSynology},
	{"/etc/config/uLinux.conf", SystemQNAP},
	{"/etc/unraid-version", SystemUnraid},
	{"/etc/openmediavault", SystemOpenMediaVault},
	{"/etc/pve", SystemProxmox},
	{"/usr/trim", SystemFnOS},
	{"/etc/openwrt_release", SystemOpenWrt},
	{"/etc/slackware-version", SystemSlackware},
}

var linuxAliases = map[string]RemoteSystem{
	"opensuse-leap": SystemOpenSUSE, "opensuse-tumbleweed": SystemOpenSUSE, "opensuse-slowroll": SystemOpenSUSE,
	"archarm": SystemArch, "pop": SystemPopOS, "pop-os": SystemPopOS,
	"qwrt": SystemOpenWrt, "immortalwrt": SystemOpenWrt, "lede": SystemOpenWrt,
	"amzn": SystemAmazonLinux, "ol": SystemOracleLinux, "mariner": SystemAzureLinux, "tlinux": SystemTencentOS,
	"alinux": SystemAlibabaCloudLinux, "aliyun": SystemAlibabaCloudLinux,
}

var remoteSystemCommand = func() string {
	var files strings.Builder
	for _, marker := range applianceIDs {
		files.WriteByte(' ')
		files.WriteString(marker.file)
	}
	// Read the ID as data. os-release does not need to be sourced as shell code.
	return "printf 'kernel=%s\\n' \"$(uname -s 2>/dev/null)\"; " +
		"if [ -r /etc/os-release ]; then while IFS='=' read -r key value; do " +
		"if [ \"$key\" = ID ]; then printf 'id=%s\\n' \"$value\"; break; fi; " +
		"done </etc/os-release; fi; for file in" + files.String() +
		"; do [ ! -e \"$file\" ] || printf 'marker=%s\\n' \"$file\"; done"
}()

func standardImplementation(serverID string) bool {
	value := strings.ToLower(serverID)
	for _, known := range [...]string{"openssh", "dropbear", "libssh", "tailscale"} {
		if strings.Contains(value, known) {
			return true
		}
	}
	return false
}

func classifyBanner(serverID string) RemoteSystem {
	value := strings.ToLower(serverID)
	for _, entry := range [...]struct {
		fragment string
		system   RemoteSystem
	}{
		{"win32-openssh", SystemWindows}, {"windows", SystemWindows}, {"microsoft", SystemWindows},
		{"darwin", SystemDarwin}, {"macos", SystemDarwin},
		{"ubuntu", SystemUbuntu}, {"debian", SystemDebian}, {"freebsd", SystemFreeBSD},
	} {
		if strings.Contains(value, entry.fragment) {
			return entry.system
		}
	}
	return SystemUnknown
}

func classifyProbe(output string) RemoteSystem {
	var kernelName, id string
	markerPosition := len(applianceIDs)
	for raw := range strings.SplitSeq(output, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(raw), "=")
		if !found {
			continue
		}
		switch key {
		case "kernel":
			kernelName = strings.ToLower(strings.TrimSpace(value))
		case "id":
			id = strings.ToLower(strings.Trim(strings.TrimSpace(value), "\"'"))
		case "marker":
			file := strings.TrimSpace(value)
			for i := 0; i < markerPosition; i++ {
				if applianceIDs[i].file == file {
					markerPosition = i
					break
				}
			}
		}
	}
	for _, fixed := range [...]struct {
		prefix string
		system RemoteSystem
	}{
		{"darwin", SystemDarwin}, {"freebsd", SystemFreeBSD},
	} {
		if strings.HasPrefix(kernelName, fixed.prefix) {
			return fixed.system
		}
	}
	for _, tag := range [...]string{"mingw", "cygwin", "msys", "windows"} {
		if strings.Contains(kernelName, tag) {
			return SystemWindows
		}
	}
	if strings.HasPrefix(kernelName, "vmkernel") {
		return SystemESXi
	}
	if kernelName == "aix" {
		return SystemAIX
	}
	if markerPosition < len(applianceIDs) {
		return applianceIDs[markerPosition].system
	}
	if known := linuxAliases[id]; known != SystemUnknown {
		return known
	}
	if known := ParseRemoteSystem(id); known.IsLinux() {
		return known
	}
	if strings.HasPrefix(kernelName, "linux") {
		return SystemLinux
	}
	return SystemUnknown
}

const (
	remoteSystemProbeTimeout = 1500 * time.Millisecond
	systemProbeLimit         = 4 << 10
)

func (conn *Conn) detectRemoteSystem(client *ssh.Client, serverID string) (RemoteSystem, bool) {
	guess := classifyBanner(serverID)
	switch guess {
	case SystemWindows, SystemDarwin, SystemFreeBSD:
		return guess, true
	}
	conn.waitPrimaryShell()
	if conn.ctx.Err() != nil {
		return guess, false
	}
	ctx, cancel := context.WithTimeout(conn.ctx, remoteSystemProbeTimeout)
	defer cancel()

	probes := conn.probeState()
	probes.begin()
	type report struct {
		system RemoteSystem
		err    error
	}
	answered := make(chan report, 1)
	go func() {
		session, err := client.NewSession()
		if err != nil {
			answered <- report{err: err}
			return
		}
		// A minimal server can close the whole connection when a command
		// channel is interrupted. Let it finish even if the UI stops waiting.
		if ctx.Err() != nil {
			_ = session.Close()
			answered <- report{}
			return
		}
		defer session.Close()
		output := &commandCapture{remaining: systemProbeLimit}
		session.Stdout = output.writer(false)
		err = session.Run(remoteSystemCommand)
		answer := report{err: err}
		data := output.finish()
		if err == nil && !data.Truncated {
			answer.system = classifyProbe(string(data.Output))
		}
		answered <- answer
	}()
	select {
	case report := <-answered:
		probes.end(report.err)
		if report.system != SystemUnknown && !(report.system == SystemLinux && guess.IsLinux()) {
			return report.system, true
		}
	case <-ctx.Done():
		probes.end(nil)
	}
	return guess, false
}
