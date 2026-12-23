package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

type hostObject = map[string]any

func hostMap(v any) hostObject {
	if text, ok := v.(string); ok && strings.HasPrefix(text, "{") {
		var o hostObject
		if json.Unmarshal([]byte(text), &o) == nil {
			return o
		}
	}
	o, _ := v.(hostObject)
	return o
}
func hostField(o hostObject, names ...string) string {
	for _, name := range names {
		switch v := o[name].(type) {
		case string:
			if v != "" {
				return strings.TrimSpace(v)
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case int:
			return strconv.Itoa(v)
		}
	}
	return ""
}
func hostObjects(v any) []hostObject {
	var out []hostObject
	switch items := v.(type) {
	case []any:
		for _, item := range items {
			if x := hostMap(item); x != nil {
				out = append(out, x)
			}
		}
	case hostObject:
		ids := make([]string, 0, len(items))
		for k := range items {
			ids = append(ids, k)
		}
		slices.Sort(ids)
		for _, id := range ids {
			if x := hostMap(items[id]); x != nil {
				if x["id"] == nil {
					x["id"] = id
				}
				out = append(out, x)
			}
		}
	}
	return out
}

func (h *sourceHost) rdpDomain(domain string) {
	if domain != "" && strings.EqualFold(h.protocol, "rdp") && h.user != "" && !strings.ContainsAny(h.user, "@\\") {
		h.user = domain + "\\" + h.user
	}
}

func rdmProtocol(v string) string {
	switch v {
	case "77":
		return "ssh"
	case "1":
		return "rdp"
	}
	return v
}

func (r *hostReader) structured(file string, data []byte) error {
	var raw any
	if r.kind == "Tabby" {
		if yaml.Unmarshal(data, &raw) != nil {
			return errHostFile
		}
	} else {
		dec := json.NewDecoder(bytes.NewReader(data))
		if dec.Decode(&raw) != nil {
			return errHostFile
		}
		if r.kind == "Electerm" && hostMap(raw)["bookmarks"] == nil {
			if _, isList := raw.([]any); !isList {
				rows := []any{raw}
				for {
					var item hostObject
					if e := dec.Decode(&item); e == io.EOF {
						break
					} else if e != nil || len(rows) >= hostCountLimit {
						return errHostFile
					}
					rows = append(rows, item)
				}
				raw = rows
			}
		} else if dec.Decode(&struct{}{}) != io.EOF {
			return errHostFile
		}
	}
	o := hostMap(raw)
	var tabbyLogins map[tabbyAccount]string
	var defaults map[string]hostObject
	if r.kind == "Tabby" {
		var err error
		o, tabbyLogins, err = r.tabbyConfig(o)
		if err != nil {
			return err
		}
		defaults = map[string]hostObject{}
	}
	if r.kind == "XPipe" {
		if r.stores == nil {
			r.stores = map[string]hostObject{}
			r.entries = map[string]hostObject{}
		}
		id := path.Base(path.Dir(file))
		switch path.Base(file) {
		case "category.json":
			if uuid := hostField(o, "uuid"); uuid != "" && uuid != "bfb0b51a-e7a3-4ce4-8878-8d4cb5828d6c" && uuid != "97458c07-75c0-4f9d-a06e-92d8cdf67c40" {
				r.groups[uuid] = sourceFolder{hostField(o, "name"), hostField(o, "parentUuid")}
			}
		case "entry.json":
			r.entries[id] = o
		default:
			r.stores[id] = o
		}
		return nil
	}
	if r.kind == "ServerBox" && o["spis"] != nil {
		nodes, creds := hostMap(o["nodes"]), hostMap(o["credentials"])
		for _, s := range hostObjects(o["spis"]) {
			target := s
			if nested := hostMap(s["ssh"]); nested != nil {
				target = nested
			}
			routes := hostObjects(s["routes"])
			if len(routes) > 0 {
				target = nil
				for _, route := range routes {
					if route["enabled"] == false {
						continue
					}
					n := hostMap(nodes[hostField(route, "nodeId")])
					if hostField(n, "kind") == "ssh" {
						target = n
						break
					}
				}
			}
			user := hostField(target, "user", "username")
			if user == "" {
				user = hostField(hostMap(creds[hostField(target, "credentialId")]), "user")
			}
			if user == "" {
				user = "root"
			}
			r.hosts = append(r.hosts, sourceHost{hostField(s, "name"), hostField(s, "group"), "ssh", hostField(target, "host", "ip", "address"), hostField(target, "port"), user, ""})
		}
		return nil
	}
	if r.kind == "FinalShell" && path.Base(file) == "folder.json" {
		r.groups[hostField(o, "id")] = sourceFolder{hostField(o, "name"), hostField(o, "parent_id")}
		return nil
	}
	for _, g := range hostObjects(o["groups"]) {
		if id := hostField(g, "id", "_id"); id != "" {
			r.groups[id] = sourceFolder{hostField(g, "name", "title"), hostField(g, "parentId", "parent_id", "parentGroupId")}
			if r.kind == "Tabby" {
				defaults[id] = hostMap(g["defaults"])
			}
		}
	}
	if r.kind == "Electerm" {
		for _, g := range hostObjects(o["bookmarkGroups"]) {
			id := hostField(g, "id", "_id")
			if id == "" || id == "default" {
				continue
			}
			f := r.groups[id]
			f.name = hostField(g, "title", "name")
			r.groups[id] = f
			for _, k := range []string{"bookmarkIds", "bookmarkGroupIds"} {
				ids, _ := g[k].([]any)
				for _, child := range ids {
					cid, _ := child.(string)
					if k == "bookmarkIds" {
						r.members[cid] = id
					} else {
						x := r.groups[cid]
						x.parent = id
						r.groups[cid] = x
					}
				}
			}
		}
	}
	var items []hostObject
	if o == nil {
		items = hostObjects(raw)
	} else {
		collection := map[string]string{"WindTerm": "sessions", "Electerm": "bookmarks", "Xterminal": "servers", "Tabby": "profiles", "UniTerm": "connections", "Remote Desktop Manager": "Connections", "ServerBox": "servers"}[r.kind]
		if list, ok := o[collection]; ok {
			items = hostObjects(list)
		} else {
			items = []hostObject{o}
		}
	}
	if len(items) > hostCountLimit {
		return errHostFile
	}
	if r.kind == "WindTerm" && r.windRoot != "" {
		if err := r.windTermLogins(items); err != nil {
			return err
		}
	}
	if r.kind == "UniTerm" {
		if err := r.unitermPasswords(o, items); err != nil {
			return err
		}
	}
	for _, v := range items {
		h := sourceHost{hostField(v, "name", "title", "label"), hostField(v, "group"), hostField(v, "protocol", "type"), hostField(v, "host", "address", "ip"), hostField(v, "port"), hostField(v, "user", "username", "user_name"), ""}
		switch r.kind {
		case "ServerBox":
			if c := hostMap(v["ssh"]); c != nil {
				h.address, h.port, h.user = hostField(c, "ip", "host"), hostField(c, "port"), hostField(c, "user")
			}
		case "WindTerm":
			h = sourceHost{hostField(v, "session.label"), strings.ReplaceAll(hostField(v, "session.group"), ">", "/"), hostField(v, "session.protocol"), hostField(v, "session.target", "session.host"), hostField(v, "session.port"), hostField(v, "session.user"), ""}
			login := hostMap(v["session.autoLogin"])
			user := hostField(login, "session.user", "username", "user")
			if h.user == "" {
				if prefix, _, ok := strings.Cut(h.address, "@"); ok {
					h.user = prefix
				} else {
					h.user = user
				}
			}
			if !r.input.skipUnlock && (user == "" || h.user == user) && login["PasswordEnabled"] != false && login["Public Key"] == nil && hostField(v, "session.identityFile", "ssh.identityFilePath", "ssh.identityFilePath.linux", "ssh.identityFilePath.macos", "ssh.identityFilePath.windows") == "" {
				h.password, _ = login["Password"].(string)
			}
		case "Electerm":
			auth := strings.ToLower(hostField(v, "authType"))
			if (auth == "" || auth == "password") && hostField(v, "privateKey") == "" && (h.protocol == "" || strings.EqualFold(h.protocol, "ssh")) {
				h.password, _ = v["password"].(string)
			}
			if id := r.members[hostField(v, "id", "_id")]; id != "" {
				h.group = r.folder(id)
			}
		case "FinalShell":
			h.group = hostField(v, "parent_id")
			switch hostField(v, "conection_type", "connection_type") {
			case "100", "":
				h.protocol = "ssh"
			case "101":
				h.protocol = "rdp"
			default:
				r.skipped++
				continue
			}
		case "Xterminal":
			h.group = hostField(v, "groupId")
		case "Remote Desktop Manager":
			h = sourceHost{hostField(v, "Name"), hostField(v, "Group"), rdmProtocol(hostField(v, "ConnectionType")), hostField(v, "Url", "Host"), hostField(v, "Port"), hostField(v, "UserName", "Username"), ""}
			for _, k := range []string{"Terminal", "RDP"} {
				opts := hostMap(v[k])
				if x := hostField(opts, "Host"); x != "" {
					h.address = x
				}
				if x := hostField(opts, "HostPort", "Port"); x != "" {
					h.port = x
				}
				if x := hostField(opts, "Username", "UserName"); x != "" {
					h.user = x
				}
			}
			h.rdpDomain(hostField(hostMap(v["RDP"]), "Domain"))
		case "Tabby":
			opt := hostObject{}
			for _, layer := range []hostObject{hostMap(o["profileDefaults"]), defaults[h.group]} {
				maps.Copy(opt, hostMap(hostMap(layer["ssh"])["options"]))
			}
			maps.Copy(opt, hostMap(v["options"]))
			if h.protocol != "ssh" || hostField(opt, "jumpHost", "proxyCommand", "socksProxyHost", "httpProxyHost") != "" {
				r.skipped++
				continue
			}
			h.address, h.port, h.user = hostField(opt, "host"), hostField(opt, "port"), hostField(opt, "user", "username")
			if _, set := opt["user"]; !set && h.user == "" {
				h.user = "root"
			}
			switch hostField(opt, "auth") {
			case "", "password", "keyboardInteractive":
				if !r.input.skipUnlock {
					h.password, _ = opt["password"].(string)
				}
				if h.password == "" && !r.input.skipUnlock {
					port := h.port
					if port == "" {
						port = "22"
					}
					h.password = tabbyLogins[tabbyAccount{h.address, h.user, port}]
				}
			}
			if _, ok := r.groups[h.group]; ok {
				h.group = r.folder(h.group)
			}
		case "UniTerm":
			if hostField(v, "proxyId", "tunnelSSHConnId") != "" {
				r.skipped++
				continue
			}
			auth := strings.ToLower(hostField(v, "authType"))
			if !r.input.skipUnlock && (auth == "" || auth == "password") {
				if pass, ok := v["password"].(string); ok && !strings.HasPrefix(pass, "enc:") {
					h.password = pass
				}
			}
			h.rdpDomain(hostField(v, "rdpDomain"))
			h.group = r.folder(hostField(v, "groupId"))
			if strings.EqualFold(h.protocol, "serial") {
				h.address = hostField(v, "serialPort")
				r.serialPort(h, hostField(v, "serialBaudRate"), hostField(v, "serialDataBits"), hostField(v, "serialStopBits"), hostField(v, "serialParity"), "")
				continue
			}
		}
		r.hosts = append(r.hosts, h)
	}
	return nil
}

func (r *hostReader) xpipeHosts() {
	ids := make([]string, 0, len(r.stores))
	refs := map[string]string{}
	for id, entry := range r.entries {
		refs[hostField(entry, "uuid")] = id
	}
	for id := range r.stores {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		store, entry := r.stores[id], r.entries[id]
		if store["host"] == nil {
			continue
		}
		identity := hostMap(store["identity"])
		if ref := hostField(identity, "ref"); ref != "" {
			identity = r.stores[refs[ref]]
		}
		r.hosts = append(r.hosts, sourceHost{hostField(entry, "name"), hostField(entry, "categoryUuid"), hostField(store, "type"), hostField(store, "host"), hostField(store, "port"), hostField(identity, "username", "user"), ""})
	}
}

func (r *hostReader) xterminalDB(file string) error {
	const query = `SELECT store_key,payload FROM local_store WHERE store_key LIKE '%-GeneralDatabaseLocalImp-SERVER' OR store_key LIKE '%-GeneralDatabaseLocalImp-ServerDatabaseLocalImp' OR store_key LIKE '%-GeneralDatabaseLocalImp-rdp' LIMIT 20001`
	rows := 0
	return readImportTable(file, "local_store", query, func(col func(int32) string, size func(int32) int32) error {
		rows++
		r.remaining -= int(size(0) + size(1))
		if rows > 20000 || r.remaining < 0 {
			return errors.New("配置文件过大")
		}
		account, kind, _ := strings.Cut(col(0), "-GeneralDatabaseLocalImp-")
		var v hostObject
		if json.Unmarshal([]byte(col(1)), &v) != nil {
			r.skipped++
			return nil
		}
		id := func(key string) string {
			if value := hostField(v, key); value != "" {
				return account + "\x00" + value
			}
			return ""
		}
		if kind == "SERVER" {
			r.groups[id("_id")] = sourceFolder{hostField(v, "name"), id("parentId")}
			return nil
		}
		protocol := "ssh"
		if kind == "rdp" {
			protocol = "rdp"
		}
		r.hosts = append(r.hosts, sourceHost{hostField(v, "title", "name"), id("groupId"), protocol, hostField(v, "host"), hostField(v, "port"), hostField(v, "username"), ""})
		return nil
	})
}
