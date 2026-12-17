package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/zatxm/sshsail/internal/charset"
)

// Only new profiles accept connection details. A model cannot redirect a saved login.
type assistantHostOptions struct {
	Protocol, Address, User, Port string
	KeepAlive, Encoding, Transfer string
}

func (o *assistantHostOptions) validate(create bool) error {
	if create {
		if o.Protocol == "" {
			o.Protocol = "SSH"
		}
		port, ok := ports[o.Protocol]
		if !ok {
			return errors.New("未知协议")
		}
		if o.Port == "" {
			o.Port = strconv.Itoa(port)
		}
		n, err := strconv.Atoi(o.Port)
		if err != nil || n < 1 || n > 65535 {
			return errors.New("端口范围为1–65535")
		}
	} else if o.KeepAlive == "" && o.Encoding == "" && o.Transfer == "" {
		return errors.New("请指定要修改的主机选项")
	}
	if o.KeepAlive != "" {
		n, err := strconv.Atoi(o.KeepAlive)
		if err != nil || n < 0 || n > 86400 {
			return errors.New("保活间隔应为0至86400秒")
		}
	}
	if !charset.Valid(o.Encoding) {
		return errors.New("未知的终端字符编码")
	}
	if !slices.Contains([]string{"", "auto", "scp", "sftp"}, o.Transfer) {
		return errors.New("未知文件传输协议")
	}
	return nil
}

func (o assistantHostOptions) summary(lang string) string {
	var parts []string
	if o.Protocol != "" {
		parts = append(parts, o.Protocol, o.Address, localize(lang, "端口")+" "+o.Port)
		if o.User != "" {
			parts = append(parts, localize(lang, "用户名")+" "+o.User)
		}
	}
	if o.KeepAlive != "" {
		parts = append(parts, localize(lang, "保活间隔（秒）")+" "+o.KeepAlive)
	}
	if o.Encoding != "" {
		parts = append(parts, localize(lang, "字符编码")+" "+o.Encoding)
	}
	if o.Transfer != "" {
		parts = append(parts, localize(lang, "文件传输")+" "+o.Transfer)
	}
	return strings.Join(parts, " · ")
}

func (p Profile) supportsHostEncoding() bool {
	return sshAuthProtocol(p.Protocol) || p.Protocol == "Telnet" || p.Protocol == "串口"
}

func (p Profile) supportsKeepAlive() bool {
	return p.supportsHostEncoding() || p.Protocol == "FTP"
}

func (p Profile) supportsTransferChoice() bool {
	return (p.Protocol == "SSH" || p.Protocol == "Mosh") && p.authMethod() != "openssh"
}

func (p Profile) assistantOptions() string {
	values := map[string]string{"protocol": p.Protocol, "folder": p.Group}
	if p.Group == "" {
		values["folder"] = "/"
	}
	if p.Port > 0 {
		values["port"] = strconv.Itoa(p.Port)
	}
	if p.supportsKeepAlive() {
		values["keepalive"] = strconv.Itoa(p.KeepAlive)
	}
	if p.supportsHostEncoding() {
		values["encoding"], _ = charset.Normalize(p.Encoding)
	}
	if p.supportsTransferChoice() {
		values["transfer"] = p.Transfer
		if p.Transfer == "" {
			values["transfer"] = "auto"
		}
	}
	data, _ := json.Marshal(values)
	return string(data)
}

func (a *workspace) assistantSaveHost(c assistantCall, old *Profile) (string, error) {
	var next Profile
	o := c.options
	if c.name == "rename_host" {
		next = *old
		next.Name = strings.TrimSpace(c.destination)
	} else {
		if err := o.validate(old == nil); err != nil {
			return "", err
		}
		if old == nil {
			next = Profile{Name: strings.TrimSpace(c.host), Protocol: o.Protocol, Address: o.Address, User: o.User, Group: c.folder}
			if next.Group == "/" {
				next.Group = ""
			}
			next.Port, _ = strconv.Atoi(o.Port)
			if sshAuthProtocol(next.Protocol) {
				next.Auth = "auto"
			}
		} else {
			next = *old
		}
		if o.Encoding != "" && !next.supportsHostEncoding() ||
			o.KeepAlive != "" && !next.supportsKeepAlive() ||
			o.Transfer != "" && !next.supportsTransferChoice() {
			return "", errors.New("该连接不支持所选主机选项")
		}
		if o.KeepAlive != "" {
			next.KeepAlive, _ = strconv.Atoi(o.KeepAlive)
		}
		if o.Encoding != "" {
			next.Encoding = o.Encoding
		}
		if o.Transfer != "" {
			next.Transfer = o.Transfer
			if o.Transfer == "auto" {
				next.Transfer = ""
			}
		}
	}
	if err := next.validateStored(); err != nil {
		return "", err
	}
	if next.JumpHost != "" && next.JumpHost == next.Name {
		return "", errors.New("不能选择自己作为跳板")
	}
	s, err := a.storeHost(old, next, hostGroupChoice{path: next.Group})
	if err != nil {
		return "", err
	}
	a.hostSaved(s, old, next)
	if old == nil {
		return a.trf("已新建主机「%s」，尚未连接", next.Name), nil
	}
	if c.name == "rename_host" {
		return a.trf("主机「%s」已改名为「%s」", old.Name, next.Name), nil
	}
	return a.trf("已应用：%s", c.title(a.cfg.Language)), nil
}
