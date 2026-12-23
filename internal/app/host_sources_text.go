package app

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"io"
	"net/url"
	"path"
	"strconv"
	"strings"
)

func hostUnescape(s string) string {
	if decoded, e := url.PathUnescape(s); e == nil {
		return strings.TrimPrefix(decoded, "\ufeff")
	}
	return s
}
func hostHexPort(s string) string {
	n, e := strconv.ParseUint(s, 16, 16)
	if e != nil {
		return "-1"
	}
	return strconv.Itoa(int(n))
}
func (r *hostReader) ini(file, text string) error {
	base := path.Base(file)
	folder := strings.TrimSuffix(file, base)
	name := strings.TrimSuffix(base, path.Ext(base))
	var section, bookmarks string
	fields := map[string]string{}
	var h sourceHost
	switch r.kind {
	case "PuTTY":
		h.name = hostUnescape(base)
	case "SecureCRT", xshellFolder, "Xshell":
		h.name, h.group = name, folder
	}
	emit := func() {
		if r.kind == "PuTTY" && strings.EqualFold(h.protocol, "serial") {
			h.address = fields["serialline"]
			stop := map[string]string{"": "1", "2": "1", "4": "2"}[fields["serialstophalfbits"]]
			flow := map[string]string{"": "n", "0": "n", "1": "x", "2": "h"}[fields["serialflowcontrol"]]
			if stop != "" && flow != "" {
				r.serialPort(h, fields["serialspeed"], fields["serialdatabits"], stop, fields["serialparity"], flow)
			} else {
				r.skipped++
			}
		} else if h.address != "" {
			r.hosts = append(r.hosts, h)
		}
		h = sourceHost{}
		clear(fields)
	}
	multi := r.kind == "PuTTY" || r.kind == "WinSCP"
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			if multi {
				emit()
				s := strings.ReplaceAll(section, "\\", "/")
				if _, label, ok := strings.Cut("/"+s, "/Sessions/"); ok || strings.HasPrefix(strings.ToLower(s), "sessions/") {
					if !ok {
						label = s[len("sessions/"):]
					}
					label = hostUnescape(label)
					h.group, h.name = path.Split(label)
					if r.kind == "WinSCP" {
						h.protocol = "sftp"
					}
				}
			}
			if r.kind == "MobaXterm" {
				bookmarks = ""
			}
			continue
		}
		key, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.Trim(strings.TrimSpace(key), "\"")
		v = strings.Trim(strings.TrimSpace(v), "\"")
		lower := strings.ToLower(key)
		switch r.kind {
		case "PuTTY", "WinSCP":
			if h.name == "" {
				continue
			}
			switch lower {
			case "serialline", "serialspeed", "serialdatabits", "serialstophalfbits", "serialparity", "serialflowcontrol":
				if d, ok := strings.CutPrefix(v, "dword:"); ok {
					n, e := strconv.ParseUint(d, 16, 32)
					if e != nil {
						return errHostFile
					}
					v = strconv.FormatUint(n, 10)
				}
				fields[lower] = v
			case "hostname":
				h.address = hostUnescape(v)
			case "username":
				h.user = hostUnescape(v)
			case "portnumber":
				h.port = v
				if s, ok := strings.CutPrefix(v, "dword:"); ok {
					h.port = hostHexPort(s)
				}
			case "protocol":
				h.protocol = v
			case "fsprotocol":
				switch v {
				case "5":
					h.protocol = "ftp"
				case "0", "1", "2":
					h.protocol = "sftp"
				default:
					h.protocol = "unsupported"
				}
			case "isworkspace":
				if v == "1" {
					h = sourceHost{}
				}
			}
		case "MobaXterm":
			if !strings.HasPrefix(strings.ToLower(section), "bookmarks") {
				continue
			}
			if lower == "subrep" {
				bookmarks = v
				continue
			}
			parts := strings.SplitN(v, "#", 4)
			if len(parts) < 3 {
				continue
			}
			fields := strings.SplitN(parts[2], "%", 5)
			if len(fields) < 3 {
				continue
			}
			protocol := map[string]string{"0": "ssh", "1": "telnet", "4": "rdp", "5": "vnc", "7": "ftp"}[fields[0]]
			if protocol == "" {
				r.skipped++
				continue
			}
			h = sourceHost{name: key, group: bookmarks, protocol: protocol, address: fields[1], port: fields[2]}
			if len(fields) > 3 {
				h.user = fields[3]
			}
			emit()
		case "SecureCRT":
			_, k, _ := strings.Cut(lower, ":")
			k = strings.Trim(k, "\"")
			if strings.HasSuffix(k, "] port") || k == "port" {
				fields[k] = hostHexPort(v)
			} else {
				fields[k] = v
			}
		case "Xshell", xshellFolder:
			if strings.EqualFold(section, "connection") || strings.HasPrefix(strings.ToLower(section), "connection:authentication") {
				fields[lower] = v
			}
		case "Remmina":
			if strings.EqualFold(section, "remmina") {
				fields[lower] = v
			}
		}
		if len(r.hosts)+len(r.serial) > hostCountLimit {
			return errHostFile
		}
	}
	switch r.kind {
	case "Xshell", xshellFolder:
		h.address, h.user, h.port, h.protocol = fields["host"], fields["username"], fields["port"], fields["protocol"]
	case "Remmina":
		h = sourceHost{fields["name"], fields["group"], fields["protocol"], fields["server"], fields["port"], fields["username"], ""}
	case "SecureCRT":
		h.address, h.protocol, h.user = fields["hostname"], fields["protocol name"], fields["username"]
		h.port = fields["["+strings.ToLower(h.protocol)+"] port"]
		if h.port == "" {
			h.port = fields["port"]
		}
	}
	emit()
	return nil
}

func (r *hostReader) csv(data []byte) error {
	reader := csv.NewReader(bytes.NewReader(data))
	labels, e := reader.Read()
	if e != nil {
		return errHostFile
	}
	for i, v := range labels {
		labels[i] = strings.ToLower(strings.TrimSpace(v))
	}
	for {
		row, e := reader.Read()
		if e == io.EOF {
			return nil
		}
		if e != nil || len(r.hosts) >= hostCountLimit {
			return errHostFile
		}
		var h sourceHost
		var keyPath string
		for i, v := range row {
			if r.kind == "Netcatty" && len(v) > 1 && v[0] == 39 && strings.ContainsAny(v[1:2], "=+-@\t\r") {
				v = v[1:]
			}
			switch labels[i] {
			case "name", "label":
				h.name = v
			case "hostname/ip", "host", "hostname", "url":
				h.address = v
			case "protocol", "connectiontype":
				h.protocol = v
			case "port", "hostport":
				h.port = v
			case "user", "username":
				h.user = v
			case "group", "groups":
				h.group = v
			case "keypath":
				keyPath = v
			case "password":
				if r.kind == "Netcatty" {
					h.password = v
				}
			}
		}
		if keyPath != "" || h.protocol != "" && !strings.EqualFold(h.protocol, "ssh") {
			h.password = ""
		}
		r.hosts = append(r.hosts, h)
	}
}

func (r *hostReader) xml(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	var groups []string
	for {
		token, e := d.Token()
		if e == io.EOF {
			return nil
		}
		if e != nil || len(groups) > 128 || len(r.hosts) > hostCountLimit {
			return errHostFile
		}
		switch t := token.(type) {
		case xml.StartElement:
			if r.kind == "Remote Desktop Manager" && t.Name.Local == "Connection" {
				var conn struct {
					Name, Group, Host, URL, Url, UserName, Username, ConnectionType, Port string
					Terminal                                                              struct{ Host, HostPort, Username string }
					RDP                                                                   struct{ UserName string }
				}
				if e = d.DecodeElement(&conn, &t); e != nil {
					return errHostFile
				}
				h := sourceHost{conn.Name, conn.Group, rdmProtocol(conn.ConnectionType), conn.Host, conn.Port, conn.UserName, ""}
				if conn.Terminal.Host != "" {
					h.address, h.port, h.user = conn.Terminal.Host, conn.Terminal.HostPort, conn.Terminal.Username
				}
				if h.address == "" {
					h.address = conn.Url
				}
				if h.address == "" {
					h.address = conn.URL
				}
				if h.user == "" {
					h.user = conn.RDP.UserName
				}
				if h.user == "" {
					h.user = conn.Username
				}
				r.hosts = append(r.hosts, h)
				continue
			}
			if !strings.EqualFold(t.Name.Local, "Node") {
				continue
			}
			var h sourceHost
			var domain string
			folder := ""
			for _, a := range t.Attr {
				switch strings.ToLower(a.Name.Local) {
				case "name":
					h.name = a.Value
				case "type":
					folder = a.Value
				case "domain":
					domain = a.Value
				case "hostname":
					h.address = a.Value
				case "username":
					h.user = a.Value
				case "port":
					h.port = a.Value
				case "protocol":
					h.protocol = a.Value
				}
			}
			if strings.EqualFold(folder, "Container") {
				groups = append(groups, h.name)
			} else {
				h.rdpDomain(domain)
				h.group = strings.Join(groups, "/")
				if len(h.group) > 1024 {
					return errHostFile
				}
				r.hosts = append(r.hosts, h)
				groups = append(groups, "")
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "Node") && len(groups) > 0 {
				groups = groups[:len(groups)-1]
			}
		}
	}
}
