package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	ds "github.com/zatxm/sshsail/internal/desktop"
	"github.com/zatxm/sshsail/internal/filelock"
)

var protocols = []string{"SSH", "Telnet", "串口", "VNC", "RDP", "ADB", "Mosh", "FTP", "SFTP"}
var ports = map[string]int{"SSH": 22, "Telnet": 23, "VNC": 5900, "RDP": 3389, "Mosh": 22, "FTP": 21, "SFTP": 22}
var hostName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
var userName = regexp.MustCompile(`^[[:alnum:]_.][[:alnum:]_.@+\\-]*$`)

type Profile struct {
	Credential string     `json:",omitempty"`
	Transfer   string     `json:",omitempty"`
	Audio      bool       `json:",omitzero"`
	HideBars   bool       `json:",omitzero"`
	EffectsSet bool       `json:",omitzero"`
	Effects    ds.Effects `json:",omitzero"`

	trialPassword       string
	trialKeyPass        string
	KeyPassRef          string `json:",omitempty"`
	Secret              string `json:",omitempty"`
	OTPRef              string `json:",omitempty"`
	Encoding            string `json:",omitempty"`
	UseProxy            bool   `json:",omitempty"`
	syncProxyURL        string
	preferDirect        bool
	manualSync          bool
	AlgorithmMode       string    `json:",omitempty"`
	Algorithms          string    `json:",omitempty"`
	LoginCommand        string    `json:",omitempty"`
	X11                 bool      `json:",omitempty"`
	IdentitiesOnly      bool      `json:",omitempty"`
	InteractiveOnly     bool      `json:",omitempty"`
	Clipboard           bool      `json:",omitempty"`
	Console             bool      `json:",omitempty"`
	LegacyTLS           bool      `json:",omitempty"`
	StandardSecurity    bool      `json:",omitempty"`
	ColorDepth          int       `json:",omitempty"`
	PixelEncoding       string    `json:",omitempty"`
	JumpHost            string    `json:",omitempty"`
	Tunnel              sshTunnel `json:",omitzero"`
	trialTunnelPassword string
	RDPResolution       string `json:",omitempty"`
	ADBMirror           bool   `json:",omitempty"`

	Group     string `json:",omitempty"`
	Tags      string `json:",omitempty"` // Preserve legacy metadata when editing existing hosts.
	Jump      string `json:",omitempty"`
	KeepAlive int    `json:",omitempty"`

	Auth         string `json:",omitempty"`
	Identity     string `json:",omitempty"`
	ForwardAgent bool   `json:",omitempty"`

	Name     string
	Protocol string
	Address  string
	Port     int    `json:",omitempty"`
	User     string `json:",omitempty"`
	Key      string `json:",omitempty"`
	Baud     int    `json:",omitempty"`
	DataBits string `json:",omitempty"`
	StopBits string `json:",omitempty"`
	Parity   string `json:",omitempty"`
	Flow     string `json:",omitempty"`
}

var comPort = regexp.MustCompile(`(?i)^(?:\\\\\.\\)?COM[1-9][0-9]*$`)

// HostEndpoint returns the saved network address without login or jump host details.
func HostEndpoint(protocol, address string, port int) string {
	switch protocol {
	case "串口":
		return ""
	case "ADB":
		// Network ADB targets already include the port. USB serials do not.
		if _, _, err := net.SplitHostPort(address); err != nil {
			return ""
		}
		return address
	}
	if address == "" || port < 1 || port > 65535 {
		return ""
	}
	return net.JoinHostPort(address, strconv.Itoa(port))
}

func (p Profile) validate() error { return p.validateOn(runtime.GOOS) }

// Synced devices retain serial profiles from other systems for later use.
func (p Profile) validateStored() error {
	if p.Protocol == "串口" {
		if comPort.MatchString(p.Address) {
			return p.validateOn("windows")
		}
		return p.validateOn("linux")
	}
	return p.validate()
}
func (p Profile) validateOn(platform string) error {
	if strings.TrimSpace(p.Name) == "" || strings.ContainsAny(p.Name, "\r\n\x00") {
		return errors.New("请输入连接名称")
	}
	if !slices.Contains(protocols, p.Protocol) {
		return errors.New("未知协议")
	}
	if err := p.validateOptions(); err != nil {
		return err
	}
	if p.KeepAlive < 0 || p.KeepAlive > 86400 {
		return errors.New("保活间隔应为0至86400秒")
	}
	if p.Protocol == "ADB" {
		return validateADBTarget(p.Address)
	}
	if p.Protocol == "串口" {
		if platform == "windows" {
			if !comPort.MatchString(p.Address) {
				return errors.New("请输入COM端口，例如COM3")
			}
		} else if !strings.HasPrefix(filepath.Clean(p.Address), "/dev/") || strings.ContainsAny(p.Address, "\r\n\x00") {
			return errors.New("串口设备应位于 /dev下")
		}
		if p.Baud <= 0 || p.Baud > 16000000 || !slices.Contains([]string{"5", "6", "7", "8"}, p.DataBits) || !slices.Contains([]string{"1", "2"}, p.StopBits) || !slices.Contains([]string{"n", "e", "o"}, p.Parity) || !slices.Contains([]string{"n", "h", "x"}, p.Flow) {
			return errors.New("请检查串口参数")
		}
		return nil
	}
	if !hostName.MatchString(p.Address) && net.ParseIP(p.Address) == nil {
		return errors.New("请输入有效的主机名或IP地址")
	}
	if p.Port < 1 || p.Port > 65535 {
		return errors.New("端口范围为1–65535")
	}
	if p.User != "" && !userName.MatchString(p.User) {
		return errors.New("用户名含有不支持的字符")
	}
	if p.Auth != "" && !slices.Contains(authIDs, p.Auth) {
		return errors.New("未知的认证方式")
	}
	if p.Identity != "" && (!safeID(p.Identity) || p.Key != "") {
		return errors.New("无效的SSH身份")
	}
	if p.Jump != "" && !hostName.MatchString(p.Jump) && net.ParseIP(p.Jump) == nil {
		return errors.New("跳板主机需要是主机名、IP或OpenSSH别名")
	}
	if p.Key != "" && (!filepath.IsAbs(p.Key) || strings.ContainsAny(p.Key, "\r\n\x00")) {
		return errors.New("私钥需要使用绝对路径")
	}
	return nil
}

var authIDs = []string{"auto", "password", "key", "agent", "gssapi", "interactive", "openssh"}
var authLabels = []string{"自动", "密码", "私钥", "SSH Agent", "Kerberos（GSSAPI）", "交互式认证", "系统OpenSSH配置"}

func (p Profile) supportsFiles() bool {
	return p.Protocol == "SSH" || p.Protocol == "Mosh" || p.Protocol == "SFTP" || p.Protocol == "FTP"
}

func sshAuthProtocol(protocol string) bool {
	return protocol == "SSH" || protocol == "Mosh" || protocol == "SFTP"
}

func (p Profile) authMethod() string {
	if p.Auth != "" {
		return p.Auth
	}
	if p.Key != "" || p.Identity != "" {
		return "key"
	}
	if p.Protocol == "SFTP" {
		return "auto"
	}
	return "openssh"
}
func (p Profile) sshArgs() []string {
	args := []string{"-p", strconv.Itoa(p.Port)}
	if p.Jump != "" {
		args = append(args, "-J", p.Jump)
	}
	if p.KeepAlive > 0 {
		args = append(args, "-o", "ServerAliveInterval="+strconv.Itoa(p.KeepAlive))
	}
	if p.User != "" {
		args = append(args, "-l", p.User)
	}
	if p.Key != "" {
		args = append(args, "-i", p.Key)
	}
	switch p.authMethod() {
	case "key":
		args = append(args, "-o", "IdentitiesOnly=yes", "-o", "PreferredAuthentications=publickey")
	case "agent":
		args = append(args, "-o", "IdentityFile=none", "-o", "IdentitiesOnly=no", "-o", "PreferredAuthentications=publickey")
	case "password":
		args = append(args, "-o", "PreferredAuthentications=password")
	case "interactive":
		args = append(args, "-o", "PreferredAuthentications=keyboard-interactive")
	case "gssapi":
		args = append(args, "-o", "GSSAPIAuthentication=yes", "-o", "PreferredAuthentications=gssapi-with-mic")
	}
	if p.ForwardAgent && p.authMethod() != "key" {
		args = append(args, "-A")
	} else if p.authMethod() == "key" {
		args = append(args, "-a")
	}
	return args
}
func (p Profile) command() ([]string, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	switch p.Protocol {
	case "Telnet":
		args := []string{"telnet"}
		if p.User != "" {
			args = append(args, "-l", p.User)
		}
		return append(args, p.Address, strconv.Itoa(p.Port)), nil
	}
	return nil, errors.New("此协议在应用内打开")
}

type Settings struct {
	ExportKeyRef   string              `json:",omitempty"`
	ZCode          zCodePrefs          `json:",omitzero"`
	Logs           logPrefs            `json:",omitzero"`
	Terminal       terminalDisplay     `json:",omitzero"`
	BackupScope    backupScope         `json:",omitzero"`
	AI             aiPrefs             `json:",omitzero"`
	Credentials    []sharedCredential  `json:",omitempty"`
	SessionHistory bool                `json:",omitempty"`
	Providers      []aiProvider        `json:",omitempty"`
	SyncServices   []syncPrefs         `json:",omitempty"`
	ActiveSyncID   string              `json:",omitempty"`
	MCP            mcpPrefs            `json:",omitzero"`
	FileBookmarks  map[string][]string `json:",omitempty"`
	KeyFiles       []string            `json:",omitempty"`
	Snippets       []snippet           `json:",omitempty"`
	SnippetGroups  []string            `json:",omitempty"`
	Hosts          []Profile
	HostGroups     []string `json:",omitempty"`
	GPU            bool
	Display        string                 `json:",omitempty"` // Linux window system: "", "wayland" or "x11"
	Theme          string                 `json:",omitempty"`
	Language       string                 `json:",omitempty"`
	Shortcuts      map[string]shortcutKey `json:",omitempty"`
	StartupWindow  string                 `json:",omitempty"`
	WindowSizes    []windowSize           `json:",omitzero"`
	WindowPreset   windowSize             `json:",omitzero"`
	Maximized      *bool                  `json:",omitempty"`

	AutoLockMinutes  int    `json:",omitempty"`
	AutoCheckUpdates bool   `json:",omitempty"`
	ProxyURL         string `json:",omitempty"`
	UseUpdateProxy   bool   `json:",omitempty"`
}

func (s *Settings) rememberHostGroup(group string) {
	if group != "" && !slices.Contains(s.HostGroups, group) {
		s.HostGroups = append(slices.Clip(s.HostGroups), group)
	}
}

// File identities keep using the original private key, including its passphrase and certificate.
func (s *Settings) rememberKeyFile(path string) {
	if path != "" && !slices.Contains(s.KeyFiles, path) {
		s.KeyFiles = append(slices.Clip(s.KeyFiles), path)
	}
}

func settingsPath() (string, error) {
	dir, err := dataDirectory()
	return filepath.Join(dir, "settings.json"), err
}

func loadSettings() (Settings, error) {
	dir, err := dataDirectory()
	if err != nil {
		return Settings{}, err
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Read)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	defer lock.Close()
	return readSettings(dir)
}

// Callers hold the library lock while resolving script files from settings.
func readSettings(dir string) (Settings, error) {
	var s Settings
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("读取设置失败：%w", err)
	}
	if err = loadSnippetScripts(dir, s.Snippets); err != nil {
		return s, err
	}
	s.normalizeWindowPresets()
	if !slices.Contains(autoLockMinutes, s.AutoLockMinutes) {
		s.AutoLockMinutes = 0
	}
	s.normalizeHostGroups()
	for _, h := range s.Hosts {
		if err = h.validateStored(); err != nil {
			return s, fmt.Errorf("%s：%w", h.Name, err)
		}
		s.rememberKeyFile(h.Key)
		s.rememberKeyFile(h.Tunnel.Key)
	}
	return s, nil
}
func saveSettings(s Settings) error {
	return writeSettings(func(string) (Settings, error) { return s, nil })
}

// Read-modify-write operations run their update under the same lock as saves and restores.
func updateSettings(change func(*Settings) error) (Settings, error) {
	var s Settings
	err := writeSettings(func(dir string) (Settings, error) {
		var err error
		s, err = readSettings(dir)
		if err == nil {
			err = change(&s)
		}
		return s, err
	})
	return s, err
}

func writeSettings(update func(string) (Settings, error)) error {
	dir, err := dataDirectory()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Write)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = finishRestore(dir); err != nil {
		return err
	}
	s, err := update(dir)
	if err != nil {
		return err
	}
	return commitSettings(dir, s)
}
