package app

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zalando/go-keyring"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/filelock"
	"go.uber.org/zap"
)

type visit struct {
	ID, Name, Protocol, Result string
	Start, End                 time.Time
	Connected                  time.Time `json:",omitzero"`
	Address, User              string    `json:",omitempty"`
	Star                       bool
}
type visitEdit func([]visit) []visit
type visitWriter struct {
	jobs chan visitEdit
	done chan struct{}
}

func visitFile() string { d, _ := dataDirectory(); return filepath.Join(d, "session-history.json") }
func readVisits(f string) (v []visit, e error) {
	b, e := os.ReadFile(f)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e == nil {
		e = json.Unmarshal(b, &v)
	}
	return v, e
}
func editVisits(file string, edit visitEdit) error {
	lock, e := filelock.Acquire(file+".lock", filelock.Write)
	if e != nil {
		return e
	}
	defer lock.Close()
	v, e := readVisits(file)
	if e != nil {
		return e
	}
	v = edit(v)
	if len(v) > 1000 {
		remaining := len(v) - 1000
		v = slices.DeleteFunc(v, func(x visit) bool {
			if remaining > 0 && !x.Star {
				remaining--
				return true
			}
			return false
		})
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return writeAtomic(file, bytes.NewReader(b))
}
func (a *workspace) queueVisit(edit visitEdit) {
	if a.journal == nil {
		j := &visitWriter{make(chan visitEdit, 24), make(chan struct{})}
		a.journal = j
		file := visitFile()
		go func() {
			defer close(j.done)
			for job := range j.jobs {
				if e := editVisits(file, job); e != nil {
					zap.L().Warn("写入会话历史失败", logError(e))
				}
			}
		}()
	}
	a.journal.jobs <- edit
}
func (a *workspace) startVisit(t *tab) {
	if !a.cfg.SessionHistory || t.visitID != "" || a.isPageTab(t) {
		return
	}
	v := visit{ID: rand.Text(), Name: "本地终端", Protocol: "Local", Start: time.Now().UTC()}
	if p := t.profile; p != nil {
		v.Name = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, p.Name)
		v.Protocol = p.Protocol
		v.Address = p.Address
		v.User = p.User
	}
	if t.profile == nil || t.term != nil && t.term.link != nil || t.remote != nil && t.remote.session != nil {
		v.Connected = v.Start
	}
	t.visitID = v.ID
	a.queueVisit(func(list []visit) []visit { return append(list, v) })
}
func (a *workspace) endVisit(t *tab, outcome string) {
	id := t.visitID
	if id == "" {
		return
	}
	t.visitID = ""
	end := time.Now().UTC()
	a.queueVisit(func(l []visit) []visit {
		for i := range l {
			if l[i].ID == id {
				l[i].End = end
				l[i].Result = outcome
				break
			}
		}
		return l
	})
}
func (a *workspace) journalSettings() (*ui.Element, func()) {
	enabled := ui.Switch("", a.cfg.SessionHistory)
	enabled.OnToggle(func(on bool) {
		cfg := a.cfg
		cfg.SessionHistory = on
		if !a.savePreferences(cfg) {
			enabled.SetChecked(!on)
			return
		}
		for _, t := range a.tabs {
			if on {
				a.startVisit(t)
			} else {
				a.endVisit(t, "已停止记录")
			}
		}
	})
	v, _ := readVisits(visitFile())
	var bytes int64
	if st, e := os.Stat(visitFile()); e == nil {
		bytes = st.Size()
	}
	return settingsPair(settingControl("history", a.tr("记录会话连接历史"), enabled.Label(a.tr("记录会话连接历史"))),
		settingControl("notes", a.trf("%d条记录", len(v)), ui.Text(fmt.Sprintf("%.1f KiB", float64(bytes)/1024)).Muted(), iconButton("eye", a.tr("查看会话历史"), a.historyPage)), 54, 18)
}
func (a *workspace) historyPage() {
	file := visitFile()
	visits, e := readVisits(file)
	if e != nil {
		a.noticeError(e.Error())
		return
	}
	a.showSettingsPage("history", a.historyContent(file, visits))
}

func (a *workspace) historyContent(file string, visits []visit) *ui.Element {
	var paint func()
	refresh := func() {
		updated, err := readVisits(file)
		if err != nil {
			a.noticeError(err.Error())
			return
		}
		visits = updated
		paint()
	}
	clearRows := func(all bool) {
		ids := map[string]bool{}
		for _, v := range visits {
			if all || !v.Star {
				ids[v.ID] = true
			}
		}
		a.showDialog(a.deleteDialog(a.trf("%d条会话历史记录", len(ids)), nil, a.deleteButton(func() {
			e := editVisits(file, func(v []visit) []visit {
				return slices.DeleteFunc(v, func(x visit) bool { return ids[x.ID] && (all || !x.Star) })
			})
			a.doc.CloseDialog()
			if e != nil {
				a.noticeError(e.Error())
				return
			}
			refresh()
		})), nil)
	}
	search := ui.TextInput("").Placeholder(a.tr("搜索会话")).Label(a.tr("搜索会话")).Height(38).Grow(1)
	spans := []string{"全部时间", "今天", "近7天", "近30天"}
	when := ui.Select(a.trOptions(spans), 0).Label(a.tr("全部时间")).Size(116, 38)
	protocols := []string{"全部协议", "Local", "SSH", "Telnet", "Mosh", "串口", "RDP", "VNC"}
	proto := ui.Select(a.trOptions(protocols), 0).Label(a.tr("协议")).Size(116, 38)
	order := ui.Select(a.trOptions([]string{"最近开始", "最早开始", "持续时间"}), 0).Label(a.tr("排序")).Size(132, 38)
	favorite := ui.Switch(a.tr("仅收藏"), false)
	view := ui.Column().Gap(8).FillWidth().Grow(1)
	prune := iconButton("sweep", a.tr("清理未收藏记录"), func() { clearRows(false) })
	clearAll := iconButton("trash", a.tr("清空历史"), func() { clearRows(true) })
	statusFilter := []string{"全部状态", "已连接", "正在连接", "已结束", "连接中断", "已停止记录", "未记录结束"}
	state := ui.Select(a.trOptions(statusFilter), 0).Label(a.tr("全部状态")).Size(130, 38)
	page := 1
	paint = func() {
		active := map[string]bool{}
		for _, t := range a.tabs {
			if t.visitID != "" {
				active[t.visitID] = true
			}
		}
		statusOf := func(v visit) string {
			if v.Result != "" {
				return v.Result
			}
			if !active[v.ID] {
				return "未记录结束"
			}
			if v.Connected.IsZero() {
				return "正在连接"
			}
			return "已连接"
		}
		list := slices.Clone(visits)
		q := strings.ToLower(strings.TrimSpace(search.Text()))
		now := time.Now()
		var since time.Time
		switch when.Selected() {
		case 1:
			since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		case 2:
			since = now.AddDate(0, 0, -7)
		case 3:
			since = now.AddDate(0, 0, -30)
		}
		list = slices.DeleteFunc(list, func(v visit) bool {
			return favorite.Checked() && !v.Star || v.Start.Before(since) || proto.Selected() != 0 && v.Protocol != protocols[proto.Selected()] || state.Selected() != 0 && statusOf(v) != statusFilter[state.Selected()] || q != "" && !strings.Contains(strings.ToLower(v.Name+" "+v.Protocol+" "+v.Address+" "+v.User), q)
		})
		duration := func(v visit) time.Duration {
			if !v.End.IsZero() {
				return v.End.Sub(v.Start)
			}
			if active[v.ID] {
				return now.Sub(v.Start)
			}
			return 0
		}
		slices.SortStableFunc(list, func(x, y visit) int {
			if order.Selected() == 1 {
				return x.Start.Compare(y.Start)
			}
			if order.Selected() == 2 {
				return cmp.Compare(duration(y), duration(x))
			}
			return y.Start.Compare(x.Start)
		})
		const size = 30
		pages := (len(list) + size - 1) / size
		prune.Disabled(!slices.ContainsFunc(visits, func(v visit) bool { return !v.Star }))
		clearAll.Disabled(len(visits) == 0)
		if pages == 0 {
			page = 1
			label := "暂无记录"
			if len(visits) > 0 {
				label = "没有匹配的会话"
			}
			view.Children(ui.Box(ui.Text(a.tr(label)).Muted()).Center().Fill())
			return
		}
		page = max(1, min(page, pages))
		rows := list[(page-1)*size : min(page*size, len(list))]
		cell := func(text string, width float32) *ui.Element {
			return ui.Text(text).Width(width).Clip().Tooltip(text)
		}
		header := ui.Row(ui.Text(a.tr("名称")).Muted().Grow(1), cell(a.tr("协议"), 82), cell(a.tr("状态"), 112), cell(a.tr("开始时间"), 158), ui.Box().Width(72)).Height(38).Padding(0, 12).Gap(10)
		items := ui.VirtualList(ui.VirtualListOptions{Count: len(rows), EstimatedHeight: 46, Name: func(i int) string { return rows[i].Name }}, func(i int) *ui.Element {
			v := rows[i]
			info := func() {
				format := func(t time.Time) string {
					if t.IsZero() {
						return "—"
					}
					return t.Local().Format("2006-01-02 15:04:05")
				}
				body := ui.Column(ui.Text(v.Name+" · "+v.Protocol).Bold(), ui.Text(strings.TrimSpace(v.User+" "+v.Address)), ui.Text(a.tr("开始时间")+"  "+format(v.Start)), ui.Text(a.tr("连接时间")+"  "+format(v.Connected)), ui.Text(a.tr("结束时间")+"  "+format(v.End)), ui.Text(a.tr("持续时间")+"  "+duration(v).Round(time.Second).String()), ui.Text(a.tr(statusOf(v)))).Gap(8)
				a.showDialog(ui.Dialog(a.tr("会话详情"), body, ui.Button(a.tr("关闭"), a.doc.CloseDialog)).Width(450), nil)
			}
			starLabel := "收藏"
			if v.Star {
				starLabel = "取消收藏"
			}
			star := iconButton("star", a.tr(starLabel), func() {
				e := editVisits(file, func(all []visit) []visit {
					for i := range all {
						if all[i].ID == v.ID {
							all[i].Star = !all[i].Star
							break
						}
					}
					return all
				})
				if e != nil {
					a.noticeError(e.Error())
					return
				}
				refresh()
			})
			if v.Star {
				star.Background(a.cfg.colorTheme().Raised)
			}
			actions := ui.Row(star, iconButton("eye", a.tr("会话详情"), info)).Width(72).Gap(4)
			return ui.Row(ui.Text(v.Name).Bold().Grow(1).Clip().Tooltip(v.Name), cell(v.Protocol, 82), cell(a.tr(statusOf(v)), 112), cell(v.Start.Local().Format("2006-01-02 15:04:05"), 158), actions).Height(46).Padding(0, 12).Gap(10).FillWidth()
		})
		table := ui.Card(header, ui.Separator().FillWidth(), items.Element.Fill()).Fill().Padding(0, 2, 6, 2).Gap(0).Radius(10)
		view.Children(table, listPagination(page, pages, len(list), func(n int) { page = n; paint() }))
	}
	update := func(int) { page = 1; paint() }
	search.OnChange(func(string) { update(0) })
	when.OnSelect(update)
	proto.OnSelect(update)
	state.OnSelect(update)
	order.OnSelect(update)
	favorite.OnToggle(func(bool) { update(0) })
	paint()
	back := ui.Row(glyph("back"), ui.Text(a.tr("安全"))).Gap(6).OnClick(a.securityPage)
	head := ui.Row(back, ui.Text(a.tr("会话历史")).Bold().FontSize(20).Grow(1), iconButton("refresh", a.tr("刷新"), refresh), prune, clearAll).Gap(8)
	filters := ui.Row(search, when, proto, state, order, favorite).Gap(8).FillWidth()
	return ui.Column(head, filters, view).Gap(14).Padding(20, 24).Fill()
}
func (a *workspace) visitConnected(t *tab) {
	id := t.visitID
	if id == "" {
		return
	}
	at := time.Now().UTC()
	a.queueVisit(func(v []visit) []visit {
		for i := range v {
			if v[i].ID == id && v[i].Connected.IsZero() {
				v[i].Connected = at
				break
			}
		}
		return v
	})
}

// Only keys referenced by this application's saved login records belong to this operation.
func savedLoginRefs(s Settings) map[string]bool {
	refs := map[string]bool{}
	for _, p := range s.Hosts {
		for _, id := range []string{p.KeyPassRef, p.Tunnel.KeyPassRef} {
			if safeID(id) {
				refs["keypass-"+id] = true
			}
		}
		if safeID(p.Secret) {
			refs["password-"+p.Secret] = true
		}
		if safeID(p.Tunnel.Secret) {
			refs["password-"+p.Tunnel.Secret] = true
		}
		if safeID(p.OTPRef) {
			refs["otp-"+p.OTPRef] = true
		}
	}
	for _, c := range s.Credentials {
		if safeID(c.Secret) {
			refs["password-"+c.Secret] = true
		}
	}
	return refs
}

// Shared vault entries may also be referenced by older host records.
func forgetHostLogins(cfg Settings, remove func(string) error) (Settings, error) {
	keep := savedLoginRefs(Settings{Credentials: cfg.Credentials})
	cfg.Hosts = slices.Clone(cfg.Hosts)
	forgotten := make(map[string]bool)
	var failure error
	for key := range savedLoginRefs(Settings{Hosts: cfg.Hosts}) {
		if !keep[key] {
			if err := remove(key); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				failure = errors.Join(failure, err)
				continue
			}
		}
		forgotten[key] = true
	}
	for i := range cfg.Hosts {
		p := &cfg.Hosts[i]
		if p.Credential != "" {
			if resolved, err := cfg.credentialProfile(*p); err == nil {
				p.User = resolved.User
			}
			p.Credential = ""
		}
		if forgotten["keypass-"+p.KeyPassRef] {
			p.KeyPassRef = ""
		}
		if forgotten["keypass-"+p.Tunnel.KeyPassRef] {
			p.Tunnel.KeyPassRef = ""
		}
		if forgotten["password-"+p.Secret] {
			p.Secret = ""
		}
		if p.Tunnel.Credential != "" {
			if resolved, err := cfg.credentialProfile(p.Tunnel.profile()); err == nil {
				p.Tunnel.User = resolved.User
			}
			p.Tunnel.Credential = ""
		}
		if forgotten["password-"+p.Tunnel.Secret] {
			p.Tunnel.Secret = ""
		}
		if forgotten["otp-"+p.OTPRef] {
			p.OTPRef = ""
		}
	}
	return cfg, failure
}

func (a *workspace) forgetLogins() {
	message := a.tr("将清除保存的密码、私钥文件口令和动态验证码，并解除主机与共享凭证的关联。共享凭证会保留。下次使用密码登录时，需要重新输入密码。")
	a.showDialog(a.deleteDialog(a.tr("所有主机保存的登录凭证"), ui.Text(message), a.deleteButton(func() {
		var cfg Settings
		var keyErr error
		err := writeSettings(func(dir string) (Settings, error) {
			current, err := readSettings(dir)
			if err != nil {
				return current, err
			}
			cfg, keyErr = forgetHostLogins(current, func(key string) error { return credentials.Delete(key) })
			return cfg, nil
		})
		if err != nil {
			a.noticeError(errors.Join(err, keyErr).Error())
			return
		}
		a.applyPreferences(cfg)
		a.refreshControlRows()
		a.doc.CloseDialog()
		a.securityPage()
		if keyErr != nil {
			a.noticeError(keyErr.Error())
		}
	})).Width(480), nil)
}
