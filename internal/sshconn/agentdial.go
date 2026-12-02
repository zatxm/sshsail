package sshconn

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const openSSHAgentPipe = "\\\\.\\pipe\\openssh-ssh-agent"
const agentDialTimeout = 3 * time.Second

type AgentPreset uint8

const (
	AgentSystem AgentPreset = iota
	AgentOnePassword
	AgentBitwarden
)

func (preset AgentPreset) Address(platform, home string, exists func(string) bool) string {
	switch preset {
	case AgentOnePassword:
		switch platform {
		case "windows":
			return openSSHAgentPipe
		case "darwin":
			return filepath.Join(home, "Library", "Group Containers", "2BUA8C4S2C.com.1password", "t", "agent.sock")
		default:
			return filepath.Join(home, ".1password", "agent.sock")
		}
	case AgentBitwarden:
		if platform == "windows" {
			return openSSHAgentPipe
		}
		const socket = ".bitwarden-ssh-agent.sock"
		var directories []string
		if platform == "darwin" {
			directories = []string{"Library/Containers/com.bitwarden.desktop/Data"}
		} else {
			directories = []string{"snap/bitwarden/current", ".var/app/com.bitwarden.desktop/data"}
		}
		primary := filepath.Join(home, socket)
		if exists == nil || exists(primary) {
			return primary
		}
		for _, dir := range directories {
			candidate := filepath.Join(home, dir, socket)
			if exists(candidate) {
				return candidate
			}
		}
		return primary
	}
	return ""
}

func agentAddress(configured string) string {
	if configured == "" {
		configured = os.Getenv("SSH_AUTH_SOCK")
	}
	if configured == "" && runtime.GOOS == "windows" {
		return openSSHAgentPipe
	}
	return configured
}
func dialAgent(address string) (net.Conn, error) {
	if name, ok := strings.CutPrefix(strings.ReplaceAll(address, "/", "\\"), "\\\\.\\pipe\\"); ok {
		return dialAgentPipe("\\\\.\\pipe\\" + name)
	}
	return net.DialTimeout("unix", address, agentDialTimeout)
}

var errNoAgent = errors.New("no ssh-agent is running (SSH_AUTH_SOCK is not set)")

func agentUnreachable(address string, cause error) error {
	return fmt.Errorf("ssh-agent %s: %w", address, cause)
}
