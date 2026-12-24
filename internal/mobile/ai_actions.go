package mobile

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/sshconn"
)

type aiTask struct {
	a        *phone
	session  *session
	lines    int
	navigate func()
}

func (t *aiTask) confirm(ctx context.Context, v app.AIAction) error {
	text := v.Label
	if v.Terminal && t.session != nil {
		text += "\n会话 · " + t.session.h.Name
	}
	if v.Content != "" {
		text += "\n" + short(v.Content, 120)
	}
	return t.a.ask(ctx, "允许 AI 操作？", text, "允许")
}
func (t *aiTask) execute(ctx context.Context, v app.AIAction) (string, error) {
	type result struct {
		value string
		err   error
		conn  *sshconn.Conn
		dir   string
	}
	done := make(chan result, 1)
	a := t.a
	if !a.Post(func() {
		if ctx.Err() != nil || a.locked {
			done <- result{err: context.Canceled}
			return
		}
		a.info(v.Label)
		if v.Terminal {
			s := t.session
			if s == nil || !slices.Contains(a.sessions, s) || s.closed || s.phase != sshconn.PhaseConnected || s.reason != "" {
				done <- result{err: errors.New("请先选择已连接的会话")}
				return
			}
			switch v.Name {
			case "utc_time", "uptime", "disk_free", "resource_usage", "top_processes", "remote_directory", "list_remote_files":
				if s.conn == nil || s.h.InteractiveOnly {
					done <- result{err: errors.New("当前会话不支持远程诊断")}
					return
				}
				done <- result{conn: s.conn, dir: s.path}
				return
			}
		}
		value, err := t.apply(v)
		done <- result{value: value, err: err}
	}) {
		return "", context.Canceled
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-done:
		if r.conn != nil {
			if v.Name == "remote_directory" || v.Name == "list_remote_files" {
				client, closeClient, e := t.session.fileClient(ctx)
				if e != nil {
					return "", e
				}
				defer closeClient()
				dir := r.dir
				if dir == "" {
					dir, e = client.Getwd()
					if e != nil {
						return "", errors.New("无法读取远程目录")
					}
				}
				if v.Name == "remote_directory" {
					return dir, nil
				}
				files, e := client.ReadDir(dir)
				if e != nil {
					return "", errors.New("无法读取远程文件列表")
				}
				return v.FileList(files)
			}
			return v.Diagnostic(ctx, r.conn)
		}
		return r.value, r.err
	}
}
func (t *aiTask) apply(v app.AIAction) (string, error) {
	a := t.a
	s := t.session
	pages := map[string]func(){
		"open_hosts":             a.home,
		"new_host":               func() { a.editHost("") },
		"open_keys":              a.identities,
		"open_known_hosts":       a.known,
		"open_settings":          a.settings,
		"open_security":          a.security,
		"open_terminal_settings": a.terminalSettings,
		"open_about":             a.about,
		"open_backup":            a.backups,
		"open_ai_settings":       a.aiSettings,
		"open_toolbox":           a.tools,
		"open_notes":             a.notes,
		"open_snippets":          func() { a.commands(nil) },
		"new_snippet":            func() { a.editCommand(command{}, nil) },
		"export_backup":          func() { a.localBackup(false) },
		"restore_backup":         func() { a.localBackup(true) },
	}
	if fn := pages[v.Name]; fn != nil {
		t.navigate = fn
		return "打开" + v.Label, nil
	}
	r := a.Items
	write := func(fn func(backup.Records) error) (string, error) {
		next := a.state
		next.Items = maps.Clone(r)
		if err := fn(next.Items); err != nil {
			return "", err
		}
		if !a.save(next) {
			return "", errors.New("未能保存修改")
		}
		return "已完成 · " + v.Label, nil
	}
	switch v.Name {
	case "list_hosts", "get_host_options":
		return v.Catalog(r)
	case "list_host_folders":
		return strings.Join(hostFolders(r), "\n"), nil
	case "create_host_folder", "relocate_host_folder", "delete_host_folder":
		old, dest := v.Folder, v.Destination
		if v.Name == "create_host_folder" {
			old, dest = "", v.Folder
		}
		if v.Name != "delete_host_folder" && (dest == "" || path.Clean(dest) != dest || strings.HasPrefix(dest, "/")) {
			return "", errors.New("请输入有效的目录名称")
		}
		return write(func(items backup.Records) error {
			return app.ChangeHostFolder(items, old, parent(dest), path.Base(dest), v.Name == "delete_host_folder")
		})
	case "create_host":
		o := v.Options
		h := host{Name: v.Host, Group: strings.Trim(v.Folder, "/"), Auth: "auto"}
		h.Protocol, h.User, h.Address = o.Protocol, o.User, o.Address
		h.Port, _ = strconv.Atoi(o.Port)
		h.KeepAlive, _ = strconv.Atoi(o.KeepAlive)
		if h.Group != "" && !slices.Contains(hostFolders(r), h.Group) {
			return "", errors.New("请先创建目录")
		}
		if o.Transfer != "" || o.Encoding != "" {
			return "", errors.New("手机端暂不支持该连接选项")
		}
		return write(func(items backup.Records) error { return writeHost(items, "", h, "", "", false) })
	case "open_host", "edit_host", "rename_host", "delete_host", "move_host_to_folder", "set_host_options":
		name, e := v.Catalog(r)
		if e != nil {
			return "", e
		}
		h := get[host](r, "host/"+name)
		if !h.mobileProtocol() {
			return "", errors.New("此协议仅在桌面端可用")
		}
		switch v.Name {
		case "open_host":
			t.navigate = func() { a.home(); a.connect(h) }
			return "正在连接 · " + name, nil
		case "edit_host":
			t.navigate = func() { a.editHost(name) }
			return "打开主机设置 · " + name, nil
		case "rename_host":
			key := h.identity(r)
			h.Name = v.Destination
			return write(func(items backup.Records) error { return writeHost(items, name, h, "", key, true) })
		case "delete_host":
			return write(func(items backup.Records) error { return dropHost(items, name) })
		case "set_host_options":
			if v.Options.Encoding != "" || v.Options.Transfer != "" || v.Options.KeepAlive == "" {
				return "", errors.New("手机端仅支持修改保活间隔")
			}
			h.KeepAlive, _ = strconv.Atoi(v.Options.KeepAlive)
		case "move_host_to_folder":
			dest := strings.Trim(v.Folder, "/")
			if v.Folder == "" || dest != "" && !slices.Contains(hostFolders(r), dest) {
				return "", errors.New("请确认主机的原目录和目标目录")
			}
			h.Group = dest
		}
		return write(func(items backup.Records) error {
			k := "host/" + name
			fields := get[backup.Records](items, k)
			put(fields, "Group", h.Group)
			put(fields, "KeepAlive", h.KeepAlive)
			put(items, k, fields)
			return nil
		})
	case "list_notes", "list_snippets":
		kind := "note"
		if v.Name == "list_snippets" {
			kind = "command"
		}
		if v.Host != "" {
			return "", errors.New("按关联主机筛选笔记请使用桌面端")
		}
		var names []string
		for _, id := range keys(r, kind) {
			title := id
			if kind == "command" {
				c := get[command](r, "command/"+id)
				if v.Kind == "script" || c.ShellScript || c.ScriptFile != "" || v.Folder != "" && strings.Trim(v.Folder, "/") != c.Group {
					continue
				}
			}
			if kind == "note" {
				n := get[note](r, "note/"+id)
				if !n.plain() || v.Folder != "" && v.Folder != n.Folder {
					continue
				}
				title = n.Title
			}
			if strings.Contains(strings.ToLower(title), strings.ToLower(v.Filter)) {
				names = append(names, title)
			}
		}
		data, _ := json.Marshal(names)
		return string(data), nil
	case "read_snippet", "edit_snippet", "rename_snippet", "delete_snippet":
		c := get[command](r, "command/"+v.Snippet)
		if c.Name != v.Snippet || c.ScriptFile != "" || c.ShellScript || c.Command == "" || v.Folder != "" && strings.Trim(v.Folder, "/") != c.Group {
			return "", errors.New("未找到文本指令集")
		}
		switch v.Name {
		case "edit_snippet":
			t.navigate = func() { a.editCommand(c, nil) }
			return "打开指令集 · " + v.Snippet, nil
		case "rename_snippet":
			return write(func(items backup.Records) error { return storeCommand(items, c.Name, v.Destination, c.Command) })
		case "delete_snippet":
			return write(func(items backup.Records) error { delete(items, "command/"+c.Name); return nil })
		}
		return c.Command, nil
	case "open_note", "read_note", "create_note", "append_note", "rename_note":
		var n note
		for _, id := range keys(r, "note") {
			x := get[note](r, "note/"+id)
			if x.Title != v.Title || v.Folder != "" && v.Folder != x.Folder {
				continue
			}
			if n.ID != "" || !x.plain() {
				return "", errors.New("重名或富文本笔记，请在桌面端操作")
			}
			n = x
		}
		if v.Host != "" || v.Name == "create_note" && v.Folder != "" && r["folder/"+v.Folder] == nil {
			return "", errors.New("手机端仅支持普通文本笔记")
		}
		if v.Name == "create_note" {
			if n.ID != "" {
				return "", errors.New("已存在同名笔记")
			}
			n = note{ID: rand.Text(), Title: v.Title, Folder: v.Folder}
		} else if n.ID == "" {
			return "", errors.New("未找到笔记")
		}
		if v.Name == "rename_note" {
			if !validName(v.Destination) || len(v.Destination) > 512 {
				return "", errors.New("请输入有效标题")
			}
			n.Title = v.Destination
			return write(func(items backup.Records) error { return storeNote(items, n) })
		}
		if v.Name == "read_note" {
			return n.Body, nil
		}
		if v.Name == "open_note" {
			t.navigate = func() { a.editNote(n) }
			return "打开笔记 · " + n.Title, nil
		}
		if n.Body != "" {
			n.Body += "\n"
		}
		n.Body += v.Content
		return write(func(items backup.Records) error { return storeNote(items, n) })
	case "get_preferences":
		return "terminal_palette: " + cmp.Or(a.paletteName(), "SshSail"), nil
	case "set_preferences":
		return write(func(items backup.Records) error {
			name := v.Palette
			if name == "SshSail" {
				name = ""
			}
			setPalette(items, name)
			return nil
		})
	case "backup_status":
		if a.Sync.target().Kind == "" {
			return "未设置同步服务", nil
		}
		var enabled []string
		for _, item := range app.BackupOptions() {
			if a.scope().Enabled(item[0]) {
				enabled = append(enabled, item[1])
			}
		}
		return fmt.Sprintf("%s · 自动同步 %t · 正在同步 %t · %s · %s", a.Sync.target().Kind, a.Auto, a.syncing, cmp.Or(a.LastSync, "暂无同步记录"), strings.Join(enabled, "、")), nil
	case "sync_now", "test_sync_service", "restore_cloud_backup", "overwrite_cloud_backup":
		if v.Provider != "" && v.Provider != a.Sync.target().Kind {
			return "", errors.New("请选择对应的同步服务后重试")
		}
		if a.Sync.target().Kind == "" || a.syncing {
			return "", errors.New("同步服务未设置或正在运行")
		}
		t.navigate = func() {
			a.backups()
			switch v.Name {
			case "overwrite_cloud_backup":
				a.overwrite(a.Sync)
			case "restore_cloud_backup":
				a.runCloud("restore", a.Sync)
			case "test_sync_service":
				a.runCloud("test", a.Sync)
			default:
				a.runCloud("sync", a.Sync)
			}
		}
		return "正在发起 · " + v.Label, nil
	case "list_sessions":
		var names []string
		for _, x := range a.sessions {
			names = append(names, x.h.Name+" · "+x.h.Protocol)
		}
		return strings.Join(names, "\n"), nil
	case "session_name":
		return s.h.Name, nil
	case "session_type":
		return s.h.Protocol, nil
	case "open_session_files":
		if s.h.InteractiveOnly {
			return "", errors.New("仅交互式会话无法打开文件")
		}
		t.navigate = s.files
		return "打开文件 · " + s.h.Name, nil
	case "terminal_size", "terminal_output", "pwd":
		if s.screen == nil {
			return "", errors.New("此会话没有终端")
		}
		if v.Name == "terminal_size" {
			x, y := s.screen.Size()
			return fmt.Sprintf("%d × %d", x, y), nil
		}
		if v.Name == "pwd" {
			if cwd, ok := s.screen.WorkingDirectory(); ok {
				return cwd.Path, nil
			}
			return "终端未报告工作目录", nil
		}
		lines := strings.Split(s.screen.Text(), "\n")
		return strings.Join(lines[max(0, len(lines)-t.lines):], "\n"), nil
	}
	return "", errors.New("手机端暂不支持此操作")
}

func (n note) plain() bool {
	return !n.Canvas && (len(n.Document) == 0 || string(n.Document) == "null")
}
func storeNote(items backup.Records, n note) error {
	if !n.plain() || !validName(n.Title) || len(n.Body) > 1<<20 {
		return errors.New("请填写标题，正文不超过 1 MiB")
	}
	key := "note/" + n.ID
	m := get[backup.Records](items, key)
	if m == nil {
		m = backup.Records{}
	}
	put(m, "ID", n.ID)
	put(m, "Title", n.Title)
	if n.Folder != "" {
		put(m, "Folder", n.Folder)
	}
	put(m, "Body", n.Body)
	put(m, "Updated", time.Now().UTC())
	put(items, key, m)
	return nil
}
