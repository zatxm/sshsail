package mobile

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/hostmonitor"
)

type note struct {
	ID, Title, Body, Link string
	Canvas                bool
	Updated               time.Time
	Document              json.RawMessage `json:",omitempty"`
}
type command struct {
	Name, Command string
	ShellScript   bool
	ScriptFile    string
}

func link(text, desc string, fn func()) *ui.Element {
	return row(col(title(text), hint(desc)).Gap(6).Grow(1), icon("进入", muted)).Padding(16).Background(white).Border(edge).Radius(14).OnClick(fn).Label(text)
}
func (a *phone) settings() {
	a.show("我的", nil, scroll(
		link("密钥", "管理 SSH 私钥", a.identities),
		link("已知主机", "查看和移除已信任的主机密钥", a.known),
		link("备份和同步", "加密备份 · WebDAV", a.backups),
		link("AI 设置", "配置模型和服务地址", a.aiSettings)))
}
func (a *phone) tools() {
	a.show("工具", nil, scroll(
		link("指令集", "保存常用命令，可在远程会话中选用", func() { a.commands(nil) }),
		link("笔记", "记录配置和操作步骤", a.notes),
		link("AI 助手", "通用对话", a.assistant),
		hint("打开 SSH 会话后，从右上角「更多」查看主机监控。")))
}
func (a *phone) notes() {
	views := []*ui.Element{}
	for _, id := range keys(a.Items, "note") {
		n := get[note](a.Items, "note/"+id)
		views = append(views, link(n.Title, n.Updated.Local().Format("2006-01-02 15:04"), func() { a.editNote(n) }))
	}
	if len(views) == 0 {
		views = append(views, hint("暂无笔记"))
	}
	a.show("笔记", a.tools, scroll(views...), glyph("新增", func() { a.editNote(note{}) }))
}
func (a *phone) editNote(n note) {
	name, body := field("标题", n.Title), ui.TextArea(n.Body).Placeholder("输入笔记").Height(240).FillWidth()
	controls := []*ui.Element{name, body, primary("保存", func() {
		if !validName(name.Text()) || len(body.Text()) > 1<<20 {
			a.fail(errors.New("请填写标题，正文不超过 1 MiB"))
			return
		}
		if n.ID == "" {
			n.ID = rand.Text()
		}
		a.change(func(r backup.Records) error {
			k := "note/" + n.ID
			m := get[backup.Records](r, k)
			if m == nil {
				m = backup.Records{}
			}
			put(m, "ID", n.ID)
			put(m, "Title", name.Text())
			put(m, "Body", body.Text())
			put(m, "Updated", time.Now().UTC())
			put(r, k, m)
			return nil
		}, a.notes)
	})}
	if n.ID != "" {
		controls = append(controls, a.deleteItem("note/"+n.ID, n.Title, a.notes))
	}
	a.show("文本笔记", a.notes, scroll(controls...))
}
func (a *phone) deleteItem(k, label string, done func()) *ui.Element {
	return button("删除", func() {
		a.confirm("确认删除", label, "删除", func() { a.change(func(r backup.Records) error { delete(r, k); return nil }, done) })
	}).TextColor(red)
}
func (a *phone) commands(s *session) {
	back := a.tools
	if s != nil {
		back = s.view
	}
	views := []*ui.Element{}
	for _, id := range keys(a.Items, "command") {
		c := get[command](a.Items, "command/"+id)
		edit := func() { a.editCommand(c, s) }
		content := []*ui.Element{row(title(id).Grow(1), action("修改", edit)), ui.WrappedText(c.Command).SelectableText()}
		if s != nil {
			content = append(content, button("填入命令行", func() {
				if strings.ContainsAny(c.Command, "\r\n\x00\x1b") {
					a.fail(errors.New("仅支持单行命令"))
					return
				}
				s.draft = c.Command
				s.view()
			}))
		}
		views = append(views, tile(content...))
	}
	if len(views) == 0 {
		views = append(views, hint("暂无指令"))
	}
	a.show("指令集", back, scroll(views...), glyph("新增", func() { a.editCommand(command{}, s) }))
}
func (a *phone) editCommand(c command, s *session) {
	back := func() { a.commands(s) }
	name, text := field("名称", c.Name), field("命令", c.Command)
	parts := []*ui.Element{name, text, primary("保存", func() {
		label := strings.TrimSpace(name.Text())
		if !validName(label) || !validName(text.Text()) {
			a.fail(errors.New("请输入名称和单行命令"))
			return
		}
		a.change(func(r backup.Records) error {
			k := "command/" + label
			if c.Name != label && r[k] != nil {
				return errors.New("名称已存在")
			}
			m := get[backup.Records](r, "command/"+c.Name)
			if m == nil {
				m = backup.Records{}
			}
			delete(r, "command/"+c.Name)
			put(m, "Name", label)
			put(m, "Command", text.Text())
			put(r, k, m)
			return nil
		}, back)
	})}
	if c.Name != "" {
		parts = append(parts, a.deleteItem("command/"+c.Name, c.Name, back))
	}
	a.show("指令", back, scroll(parts...))
}
func (s *session) monitor() {
	a := s.a
	cpu, mem, net, system := title("—"), title("—"), hint(""), hint(s.h.Address)
	disks := col()
	a.show("主机监控", s.view, scroll(tile(title(s.h.Name), system),
		row(tile(hint("CPU"), cpu.FontSize(24).TextColor(blue)).Grow(1), tile(hint("内存"), mem.FontSize(24).TextColor(blue)).Grow(1)),
		tile(title("网络"), net), disks, hint("每 2 秒更新 · 离开页面后停止采集")))
	ctx := a.page
	stream := func(ctx context.Context, exchange func(io.Writer, io.Reader) error) error {
		return s.conn.RunCommandPipes(ctx, hostmonitor.Command(), exchange)
	}
	go func() {
		err := hostmonitor.Collect(ctx, stream, hostmonitor.Overview, 2*time.Second, false, func(x hostmonitor.Snapshot) {
			a.Post(func() {
				if ctx.Err() != nil {
					return
				}
				system.SetText(x.System.Name + "  " + x.System.Processor)
				cpu.SetText(fmt.Sprintf("%.1f%%", x.CPU))
				if x.Memory.Total > 0 {
					mem.SetText(fmt.Sprintf("%.1f%%", 100*(1-float64(x.Memory.Available)/float64(x.Memory.Total))))
				}
				net.SetText("接收 " + size(x.Network.Read) + "/s   发送 " + size(x.Network.Write) + "/s")
				var mounts []*ui.Element
				for _, d := range x.Disks {
					mounts = append(mounts, tile(title(d.Mount), hint(size(float64(d.Used))+" / "+size(float64(d.Total)))))
				}
				disks.Children(mounts...)
			})
		})
		if err != nil {
			a.Post(func() {
				if ctx.Err() == nil {
					a.fail(errors.New("无法读取远程 Linux 主机信息"))
				}
			})
		}
	}()
}
