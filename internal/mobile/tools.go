package mobile

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/hostmonitor"
)

type command struct {
	Name, Command, Group string
	ShellScript          bool
	ScriptFile           string
}

func link(text, desc string, fn func()) *ui.Element {
	return row(col(title(text), hint(desc)).Gap(6).Grow(1), icon("进入", muted)).Padding(16).Background(white).Border(edge).Radius(14).OnClick(fn).Label(text)
}
func (a *phone) tools() {
	a.show("工具", nil, scroll(
		link("指令集", "保存常用命令，可在远程会话中选用", func() { a.commands(nil) }),
		link("笔记", "笔记本、分区与关联主机的页面", a.notes),
		link("AI", "App 与通用对话", a.assistant),
		hint("打开 SSH 会话后，从右上角「更多」查看主机监控。")))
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
			return storeCommand(r, c.Name, label, text.Text())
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
	disks := diskPanel{Element: tile().Hidden(true)}
	a.show("主机监控", s.view, scroll(tile(title(s.h.Name), system),
		row(tile(hint("CPU"), cpu.FontSize(24).TextColor(blue)).Grow(1), tile(hint("内存"), mem.FontSize(24).TextColor(blue)).Grow(1)),
		tile(title("网络"), net), disks.Element, hint("每 2 秒更新 · 离开页面后停止采集")))
	ctx := a.page
	stream := hostmonitor.Remote(s.conn)
	go func() {
		err := hostmonitor.CollectMobileOverview(ctx, stream, 2*time.Second, func(x hostmonitor.Snapshot) {
			a.Post(func() {
				if ctx.Err() != nil {
					return
				}
				system.SetText(x.System.Name + "  " + x.System.Processor)
				if x.CPU >= 0 {
					cpu.SetText(fmt.Sprintf("%.1f%%", x.CPU))
				}
				if x.Memory.Total > 0 {
					mem.SetText(fmt.Sprintf("%.1f%%", 100*(1-float64(x.Memory.Available)/float64(x.Memory.Total))))
				}
				if x.Network.Valid {
					net.SetText("接收 " + size(x.Network.Read) + "/s   发送 " + size(x.Network.Write) + "/s")
				}
				disks.update(x.Disks)
			})
		})
		if err != nil {
			a.Post(func() {
				if ctx.Err() == nil {
					a.fail(errors.New("无法读取远程主机信息"))
				}
			})
		}
	}()
}

type diskPanel struct {
	*ui.Element
	rows []diskRow
}

type diskRow struct {
	usage, read, write *ui.Element
}

func (p *diskPanel) update(disks []hostmonitor.Disk) {
	if len(disks) != len(p.rows) {
		p.Hidden(len(disks) == 0).Children()
		p.rows = make([]diskRow, len(disks))
		for i := range p.rows {
			if i > 0 {
				p.Append(ui.Separator())
			}
			name := "磁盘"
			if len(disks) > 1 {
				name = fmt.Sprintf("磁盘 %d", i+1)
			}
			r := diskRow{usage: hint(""), read: hint(""), write: hint("")}
			read := ui.Row(app.MobileIcon("arrow-down", 16, blue), r.read).AlignItems(ui.Center).Gap(4).Grow(1).Label("读取")
			write := ui.Row(app.MobileIcon("up", 16, green), r.write).AlignItems(ui.Center).Gap(4).Grow(1).Label("写入")
			p.rows[i] = r
			p.Append(col(row(title(name).Grow(1), r.usage), row(read, write)).Gap(6))
		}
	}
	for i, d := range disks {
		r := p.rows[i]
		r.usage.SetText(size(float64(d.Used)) + " / " + size(float64(d.Total)))
		if d.IO.Valid {
			r.read.SetText(size(d.IO.Read) + "/s")
			r.write.SetText(size(d.IO.Write) + "/s")
		} else {
			r.read.SetText("—")
			r.write.SetText("—")
		}
	}
}

func storeCommand(r backup.Records, old, label, value string) error {
	if !validName(label) {
		return errors.New("请输入有效的名称")
	}
	k := "command/" + label
	if old != label && r[k] != nil {
		return errors.New("名称已存在")
	}
	m := get[backup.Records](r, "command/"+old)
	if m == nil {
		m = backup.Records{}
	}
	delete(r, "command/"+old)
	put(m, "Name", label)
	put(m, "Command", value)
	put(r, k, m)
	return nil
}
