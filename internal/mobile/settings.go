package mobile

import (
	"context"
	"errors"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

const development = "测试版"

var version = development

func section(views ...*ui.Element) *ui.Element {
	var items []*ui.Element
	for i, e := range views {
		if i > 0 {
			items = append(items, ui.Separator())
		}
		items = append(items, e)
	}
	return col(items...).Gap(0).Background(white).Radius(14).Padding(2, 14)
}
func entry(symbol, label string, fn func()) *ui.Element {
	return row(app.MobileIcon(symbol, 21, blue), ui.Text(label).Grow(1).Clip(), icon("进入", muted)).Gap(13).Height(54).Label(label).OnClick(fn)
}
func (a *phone) settings() {
	a.show("设置", nil, scroll(
		section(entry("terminal", "终端配色", a.terminalSettings), entry("cloud-sync", "备份和同步", a.backups), entry("shield-check", "安全", a.security), entry("ai", "AI", a.aiSettings)),
		section(entry("keychain", "密钥", a.identities), entry("certificate", "已知主机", a.known), entry("cloud-upload", "代理", a.proxySettings)),
		section(entry("refresh", "应用更新", a.updates), entry("info", "关于", a.about))))
}
func (a *phone) about() {
	rows := []*ui.Element{}
	for _, pair := range app.AboutFields(version) {
		rows = append(rows, row(ui.Text(pair[0]).Muted().Width(82), ui.WrappedText(pair[1]).Grow(1).SelectableText()).Padding(0, 3).MinHeight(46))
	}
	a.show("关于", a.settings, scroll(ui.Column(ui.Image(logo).Size(64, 64), title("SshSail").FontSize(21), ui.Text(runtime.GOOS+" · "+runtime.GOARCH).Muted().FontSize(13)).Center().FillWidth().Padding(18).Gap(6), section(rows...)))
}

func (a *phone) proxySettings() {
	url := field("代理地址", a.Proxy)
	a.show("代理", a.settings, scroll(tile(url, hint("例如 socks5://127.0.0.1:1081。仅用于启用了代理的连接、AI、同步服务和应用更新。")),
		primary("保存", func() {
			s := a.state
			s.Proxy = strings.TrimSpace(url.Text())
			if s.Proxy != "" {
				if _, err := app.MobileProxy(s.Proxy); err != nil {
					a.fail(err)
					return
				}
			}
			if a.save(s) {
				a.settings()
			}
		})))
}
func (a *phone) security() {
	key := get[app.HostKeys](a.Items, "export-keys/hosts")
	label := "未设置"
	if key.Valid() {
		label = "已设置"
	}
	lockLabel := "启用应用锁"
	if a.Lock.Enabled() {
		lockLabel = "更改主密码"
	}
	a.show("安全", a.settings, scroll(section(entry("lock", lockLabel, a.lockForm)),
		button("立即锁定", a.lock).Hidden(!a.Lock.Enabled()),
		section(entry("keychain", "登录凭证", a.credentials), entry("certificate", "已知主机", a.known), entry("keychain", "主机导出密钥 · "+label, a.exportKeys))))
}
func (a *phone) exportKeys() {
	k := get[app.HostKeys](a.Items, "export-keys/hosts")
	fields, read, generate := keyFields(k)
	a.show("主机导出密钥", a.security, scroll(tile(fields, button("自动生成", generate), hint("请妥善保存三项密钥。更换后，旧文件仍需原密钥才能导入。")),
		primary("保存", func() {
			v := read()
			if !v.Valid() {
				a.fail(errors.New("请填写全部三项密钥，每项最多 256 字节"))
				return
			}
			save := func() {
				a.change(func(r backup.Records) error { put(r, "export-keys/hosts", v); return nil }, a.security)
			}
			if k.Valid() && v != k {
				a.confirm("更换导出密钥", "请先保存原密钥，避免无法导入旧文件。", "更换", save)
				return
			}
			save()
		})))
}

func (a *phone) lockForm() {
	old, next, repeat := field("当前主密码", "").Password(true), field("新主密码", "").Password(true), field("确认主密码", "").Password(true)
	change := func(disable bool) {
		p, q, lock := old.Text(), next.Text(), a.Lock
		if !disable && q != repeat.Text() {
			a.fail(errors.New("两次输入的主密码不一致"))
			return
		}
		task(a, "正在验证…", nil, func(context.Context) (app.MobileLock, error) { return lock.Change(p, q, disable) }, func(v app.MobileLock) {
			s := a.state
			s.Lock = v
			if a.save(s) {
				a.security()
			}
		})
	}
	a.show("应用锁", a.security, scroll(tile(old.Hidden(!a.Lock.Enabled()), next, repeat, hint("至少输入六个字符，启动应用或手动锁定后需要验证。")).Gap(17),
		primary("保存", func() { change(false) }), button("关闭应用锁", func() { change(true) }).TextColor(red).Hidden(!a.Lock.Enabled())))
}
func (a *phone) lock() {
	if !a.Lock.Enabled() {
		return
	}
	a.locked = true
	a.doc.CloseDialog()
	input := field("主密码", "").Password(true)
	unlock := primary("解锁", nil)
	enter := func() {
		pass, l := input.Text(), a.Lock
		task(a, "正在验证…", unlock, func(context.Context) (bool, error) {
			if !l.Check(pass) {
				return false, errors.New("主密码错误")
			}
			return true, nil
		}, func(bool) { a.locked = false; a.home() })
	}
	input.OnSubmit(enter)
	unlock.OnClick(enter)
	a.show("已锁定", func() {}, scroll(ui.Column(ui.Image(logo).Size(62, 62), title("SshSail")).Center().Padding(32).FillWidth(), input, unlock))
	a.back = nil
}
func (s state) paletteName() string {
	d := get[backup.Records](s.Items, "device/preferences")
	return get[string](get[backup.Records](d, "Terminal"), "Palette")
}
func (s state) terminalColors() (ui.Color, ui.Color, ui.Color, [16][3]uint8) {
	name := s.paletteName()
	if name == "" && !s.LightTerminal {
		return ui.RGB(222, 230, 246), dark, white, palette
	}
	return app.PaletteColors(name, s.LightTerminal)
}
func (a *phone) terminalSettings() {
	names := append([]string{""}, app.PaletteNames()...)
	labels := slices.Clone(names)
	labels[0] = "默认"
	choice := ui.Select(labels, max(0, slices.Index(names, a.paletteName()))).FloatingLabel("配色方案").FillWidth().Height(46)
	light := ui.Switch("浅色背景", a.LightTerminal)
	preview := col()
	render := func() {
		name := names[choice.Selected()]
		fg, bg, _, p := app.PaletteColors(name, light.Checked())
		if name == "" && !light.Checked() {
			fg, bg, p = ui.RGB(222, 230, 246), dark, palette
		}
		color := func(i int) ui.Color { return ui.RGB(p[i][0], p[i][1], p[i][2]) }
		swatches := []*ui.Element{}
		for i := 0; i < 8; i++ {
			swatches = append(swatches, ui.Box().Height(10).Grow(1).Background(color(i)).Radius(3))
		}
		preview.Background(bg).Radius(12).Padding(16).Children(row(ui.Text("demo@server").TextColor(color(2)).Bold(), ui.Text("~ $ ls").TextColor(fg)), ui.Text("Documents    Downloads").TextColor(color(4)), row(swatches...).Gap(5))
	}
	choice.OnSelect(func(int) { render() })
	light.OnToggle(func(bool) { render() })
	render()
	a.show("终端配色", a.settings, scroll(preview, tile(choice, light), primary("保存", func() {
		s := a.state
		s.LightTerminal = light.Checked()
		s.Items = maps.Clone(s.Items)
		setPalette(s.Items, names[choice.Selected()])
		if a.save(s) {
			a.settings()
		}
	})))
}

func setPalette(r backup.Records, name string) {
	d := get[backup.Records](r, "device/preferences")
	if d == nil {
		d = backup.Records{}
		put(d, "MobilePaletteOnly", true)
	}
	t := get[backup.Records](d, "Terminal")
	if t == nil {
		t = backup.Records{}
	}
	put(t, "Palette", name)
	put(d, "Terminal", t)
	put(r, "device/preferences", d)
}
