package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/zatxm/sshsail/internal/mosh"
)

// OpenSSH authenticates the bootstrap using the same host keys, config and
// agent as an SSH tab. Only a fixed script reaches the remote shell.
const startMoshServer = `locale=$(LC_ALL=C locale -a | LC_ALL=C awk 'tolower($0) ~ /utf-?8$/ {print;exit}')
case "$locale" in ''|*[!a-zA-Z0-9_@.-]*) echo "mosh-server needs a UTF-8 locale" >&2; exit 1;; esac
exec mosh-server new -c 256 -l LANG="$locale" -l LC_ALL="$locale" -l COLORTERM=truecolor`

var moshAnnouncement = regexp.MustCompile(`(?m)^MOSH CONNECT ([0-9]{1,5}) ([A-Za-z0-9/+]{22})\r?$`)

type moshLink struct{ *mosh.Client }

func (l moshLink) send(b []byte) bool    { return l.Client.SendInput(b) != 0 }
func (l moshLink) resize(cols, rows int) { l.Client.Resize(cols, rows) }
func (l moshLink) close()                { l.Client.Close() }

func dialMosh(ctx context.Context, p Profile, cols, rows int, notify func()) (*mosh.Client, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	var host string
	var output strings.Builder
	if p.nativeSSH() {
		conn, endpoint, err := nativeSSHConnect(ctx, p, false, false)
		if err != nil {
			return nil, err
		}
		host = endpoint.Host
		reply, err := conn.RunCommand(ctx, startMoshServer, 32<<10)
		conn.Close()
		if err != nil {
			return nil, fmt.Errorf("启动远端mosh-server：%w", err)
		}
		output.Write(reply)
	} else {
		// Host may name an alias with a different HostName in ~/.ssh/config.
		base, dir, err := connectionArgs(p, false)
		if err != nil {
			return nil, err
		}
		args := append(base, "-G", "--", p.Address)
		config := backgroundSSH(ctx, args...)
		config.Dir = dir
		var settings strings.Builder
		config.Stdout = &boundedText{dst: &settings, left: 128 << 10}
		if err := config.Run(); err != nil {
			return nil, fmt.Errorf("读取SSH配置：%w", err)
		}
		host = ""
		for line := range strings.SplitSeq(settings.String(), "\n") {
			if v, ok := strings.CutPrefix(line, "hostname "); ok {
				host = strings.TrimSpace(v)
				break
			}
		}
		if host == "" {
			return nil, errors.New("SSH配置缺少HostName")
		}
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		cmd := backgroundSSH(ctx, append(base, "-T", "-o", "ConnectTimeout=15", "--", p.Address, startMoshServer)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "SSH_ASKPASS="+self, "SSH_ASKPASS_REQUIRE=force", "SSHSAIL_ASKPASS=1")
		var diag strings.Builder
		cmd.Stdout = &boundedText{dst: &output, left: 32 << 10}
		cmd.Stderr = &boundedText{dst: &diag, left: 4096}
		if err = cmd.Run(); err != nil {
			msg := strings.TrimSpace(diag.String())
			if msg == "" || strings.Contains(msg, "MOSH CONNECT") {
				msg = err.Error()
			}
			return nil, fmt.Errorf("启动远端mosh-server：%s", msg)
		}

	}
	m := moshAnnouncement.FindStringSubmatch(output.String())
	if m == nil {
		return nil, errors.New("未收到有效的MOSH CONNECT握手")
	}
	port, _ := strconv.Atoi(m[1])
	if port < 1 || port > 65535 {
		return nil, errors.New("无效的Mosh UDP端口")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("Mosh主机没有可用地址")
	}
	ip := ips[0]
	network := "udp4"
	if ip.IP.To4() == nil {
		network = "udp6"
	}
	socket, err := new(net.ListenConfig).ListenPacket(ctx, network, ":0")
	if err != nil {
		return nil, err
	}
	return mosh.Dial(mosh.Config{Conn: socket, Server: &net.UDPAddr{IP: ip.IP, Zone: ip.Zone, Port: port}, Key: m[2], Cols: cols, Rows: rows, Notify: notify})
}
