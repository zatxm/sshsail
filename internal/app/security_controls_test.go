package app

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestForgetHostLoginsKeepsSharedSecrets(t *testing.T) {
	key, password, otp := rand.Text(), rand.Text(), rand.Text()
	shared := sharedCredential{ID: rand.Text(), Name: "Team", User: "operator", Secret: key}
	p := Profile{Name: "old", Protocol: "SSH", Address: "localhost", Credential: shared.ID, Secret: key, OTPRef: otp}
	filePass, tunnelPass := rand.Text(), rand.Text()
	cfg := Settings{Credentials: []sharedCredential{shared}, Hosts: []Profile{
		p, {Name: "other", Secret: password}, {Name: "file", KeyPassRef: filePass, Tunnel: sshTunnel{KeyPassRef: tunnelPass}},
	}}
	var removed []string
	save, err := forgetHostLogins(cfg, func(k string) error {
		removed = append(removed, k)
		if k == "otp-"+otp {
			return errors.New("busy")
		}
		return nil
	})
	if err == nil || len(removed) != 4 || slices.Contains(removed, "password-"+key) || !slices.Equal(save.Credentials, cfg.Credentials) {
		t.Fatal("wrong keyring scope", removed, err)
	}
	if save.Hosts[0].Credential != "" || save.Hosts[0].Secret != "" || save.Hosts[0].OTPRef != otp || save.Hosts[0].User != shared.User || save.Hosts[1].Secret != "" || cfg.Hosts[0] != p {
		t.Fatal("incorrect host references after a partial failure")
	}
	if save.Hosts[2].KeyPassRef != "" || save.Hosts[2].Tunnel.KeyPassRef != "" || !slices.Contains(removed, "keypass-"+filePass) || !slices.Contains(removed, "keypass-"+tunnelPass) {
		t.Fatal("saved file passphrases were retained")
	}
	save, err = forgetHostLogins(save, func(k string) error {
		if k != "otp-"+otp {
			t.Fatalf("retried a removed key: %s", k)
		}
		return nil
	})
	if got := save.currentHostLogin(p); err != nil || got.Secret != "" || got.Credential != "" || got.OTPRef != "" || got.User != shared.User {
		t.Fatal("cached connection kept forgotten credentials", err)
	}
}

func TestHostMenuRemovesOnlyTheHostsSavedPassword(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	keyring.MockInit()
	p := Profile{Name: "target", Protocol: "SSH", Address: "target.example", Port: 22, Auth: "auto",
		Secret: rand.Text(), OTPRef: rand.Text(),
		Tunnel: sshTunnel{Address: "bastion.example", Port: 22, Auth: "password", Secret: rand.Text()}}
	for _, key := range []string{"password-" + p.Secret, "password-" + p.Tunnel.Secret, "otp-" + p.OTPRef} {
		if err := keyring.Set(credentialsService, key, "test-secret"); err != nil {
			t.Fatal(err)
		}
	}
	a := &workspace{cfg: Settings{Hosts: []Profile{p}}, doc: ui.View(ui.Box())}
	if err := saveSettings(a.cfg); err != nil {
		t.Fatal(err)
	}
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1120, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	const label = "移除已保存密码"
	a.editHost(0)
	paint()
	if h.node(label).ID != 0 || h.node("密码").ID == 0 {
		t.Fatal("the host editor should only offer password entry")
	}
	a.doc.CloseDialog()
	menuItem := func(profile Profile) ui.MenuItem {
		t.Helper()
		for _, item := range a.hostMenu(profile) {
			if item.Label == label {
				return item
			}
		}
		t.Fatal("the host menu is missing the saved-password action")
		return ui.MenuItem{}
	}
	item := menuItem(p)
	if item.Disabled {
		t.Fatal("the saved-password action is disabled")
	}
	item.Action()
	paint()
	if a.cfg.Hosts[0] != p || h.node("确定").ID == 0 {
		t.Fatal("removal should wait for confirmation")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("确定").ID, Action: "press"})
	paint()
	want := p
	want.Secret = ""
	if cfg, err := loadSettings(); err != nil || !slices.Equal(cfg.Hosts, []Profile{want}) || !menuItem(cfg.Hosts[0]).Disabled {
		t.Fatalf("the host's own password was not removed independently: %v", err)
	}
	if _, err := keyring.Get(credentialsService, "password-"+p.Secret); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("the removed password is still in the keyring", err)
	}
	for _, key := range []string{"password-" + p.Tunnel.Secret, "otp-" + p.OTPRef} {
		if _, err := keyring.Get(credentialsService, key); err != nil {
			t.Fatal("another credential was removed", err)
		}
	}
}

type historyTestHost struct {
	*ui.Tester
	nodes []fego.AccessNode
}

func (h *historyTestHost) SetAccessibility(nodes []fego.AccessNode) { h.nodes = slices.Clone(nodes) }
func (h *historyTestHost) node(label string) fego.AccessNode {
	for _, n := range h.nodes {
		if n.Label == label {
			return n
		}
	}
	return fego.AccessNode{}
}

func TestHistoryPaginationAndFilters(t *testing.T) {
	a := &workspace{}
	file := filepath.Join(t.TempDir(), "history.json")
	root := ui.Box(a.historyContent(file, nil)).Fill()
	a.doc = ui.View(root)
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth - 48, Height: minWindowHeight - 84, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	if host.node("暂无记录").ID == 0 || host.node("Pagination").ID != 0 {
		t.Fatal("empty history should have no pagination")
	}
	var records []visit
	for i := range 35 {
		records = append(records, visit{ID: fmt.Sprint(i), Name: fmt.Sprintf("host-%02d", i), Protocol: "SSH", Start: time.Unix(int64(i), 0)})
	}
	root.Children(a.historyContent(file, records))
	frame()
	search := host.node("搜索会话")
	for _, label := range []string{"协议", "全部时间", "全部状态", "排序"} {
		n := host.node(label)
		if n.ID == 0 || n.Bounds.Min.Y != search.Bounds.Min.Y || n.Bounds.Dy() != search.Bounds.Dy() {
			t.Fatalf("misaligned %s: %v vs %v", label, n.Bounds, search.Bounds)
		}
	}
	act := func(label, action, text string) {
		n := host.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: text})
		frame()
	}
	act("Next page", "press", "")
	if host.node("host-04").ID == 0 {
		t.Fatal("second page not visible")
	}
	act("搜索会话", "setValue", "no-such-session")
	if host.node("Pagination").ID != 0 || host.node("没有匹配的会话").ID == 0 {
		t.Fatal("filtered empty state showed pagination")
	}
	act("搜索会话", "setValue", "")
	if host.node("Pagination").ID == 0 || host.node("host-34").ID == 0 {
		t.Fatal("clearing filter did not restore page one")
	}
}

func TestSidebarLockColor(t *testing.T) {
	a := &workspace{guard: &appGuard{}}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	for _, hash := range [][]byte{nil, {1}, nil} {
		a.guard.record.Hash = hash
		a.refreshRail()
		v.Event(fego.Event{Kind: fego.Paint})
		lock := h.node("锁定")
		img := h.Snapshot()
		red := a.cfg.colorTheme().Danger
		found := false
		for y := lock.Bounds.Min.Y; y < lock.Bounds.Max.Y && !found; y++ {
			for x := lock.Bounds.Min.X; x < lock.Bounds.Max.X; x++ {
				if img.RGBAAt(x, y) == red {
					found = true
					break
				}
			}
		}
		if lock.ID == 0 || lock.Disabled == a.canLock() || found != a.canLock() {
			t.Fatalf("canLock=%t disabled=%t red=%t", a.canLock(), lock.Disabled, found)
		}
	}
}

func TestLockSettingsAndShortcut(t *testing.T) {
	g, err := newGuard(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &workspace{guard: g}
	lock, _ := a.lockSettings()
	root := ui.Box(lock).FillWidth()
	a.doc = ui.View(root)
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 780, Height: 500, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	frame()
	var master fego.AccessNode
	for _, n := range host.nodes {
		if n.Role == "switch" && n.Label == "主密码" {
			master = n
		}
		if n.Role == "switch" && n.Label == "系统解锁" && !n.Disabled {
			t.Fatal("system unlock enabled without a master password")
		}
	}
	if master.ID == 0 || master.Checked || host.node("修改主密码").ID != 0 {
		t.Fatal("initial master password controls")
	}
	view.Event(fego.Event{Kind: fego.AccessAction, Action: "press", AccessID: master.ID})
	frame()
	if a.currentDialog() == nil {
		t.Fatal("switch did not open setup")
	}
	a.doc.CloseDialog()
	frame()
	if a.canLock() {
		t.Fatal("cancel enabled master password")
	}
	if err := g.change("", "fixture-pass", false); err != nil {
		t.Fatal(err)
	}
	lock, _ = a.lockSettings()
	root.Children(lock)
	frame()
	if host.node("修改主密码").ID == 0 {
		t.Fatal("missing edit action")
	}
	a.cfg.Shortcuts = map[string]shortcutKey{"lock": {Key: "k", Alt: true}}
	if a.guardEvent(fego.Event{Kind: fego.KeyDown, Key: "L", Shift: true, Control: true}) || g.locked {
		t.Fatal("old shortcut still locks")
	}
	if !a.guardEvent(fego.Event{Kind: fego.KeyDown, Key: "K", Alt: true}) || !g.locked {
		t.Fatal("custom shortcut did not lock")
	}
}

func TestAutoLockSetting(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	a := &workspace{guard: &appGuard{}}
	root := ui.Box(a.autoLockRow()).FillWidth()
	h := &historyTestHost{Tester: &ui.Tester{Document: ui.View(root), Width: 600, Height: 480, Scale: 1}}
	v := h.Document.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	selector := func() fego.AccessNode {
		for _, node := range h.nodes {
			if node.Role == "button" && node.Label == "自动锁定" {
				return node
			}
		}
		t.Fatal("missing auto-lock selector")
		return fego.AccessNode{}
	}
	paint()
	if !selector().Disabled || selector().Value != "关闭" {
		t.Fatal("auto-lock should default to off and require a master password")
	}
	a.guard.record.Hash = make([]byte, 32)
	root.Children(a.autoLockRow())
	paint()
	for _, minutes := range []int{15, 1, 5, 10, 30, 60, 0} {
		label := "关闭"
		if minutes > 0 {
			label = fmt.Sprintf("%d分钟", minutes)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: selector().ID, Action: "press"})
		paint()
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node(label).ID, Action: "press"})
		paint()
		saved, err := loadSettings()
		if err != nil || saved.AutoLockMinutes != minutes || selector().Value != label {
			t.Fatalf("selecting %s: saved %d, displayed %q, err %v", label, saved.AutoLockMinutes, selector().Value, err)
		}
	}
}

func TestAutoLockDeadline(t *testing.T) {
	g, err := newGuard(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &workspace{guard: g}
	g.windows[a] = struct{}{}
	if err := g.change("", "fixture-pass", false); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	g.lastInput = now.Add(-time.Hour)
	if a.checkIdleLock(now, false) != 0 || g.locked {
		t.Fatal("locked with auto-lock disabled")
	}
	a.cfg.AutoLockMinutes = 1
	for _, kind := range []fego.EventKind{fego.KeyDown, fego.PointerMove, fego.PointerDown, fego.Scroll, fego.TextEdit} {
		g.lastInput = now.Add(-30 * time.Second)
		if a.idleEvent(fego.Event{Kind: kind}) || g.lastInput.Before(now) {
			t.Fatalf("input did not reset timer: %v", kind)
		}
	}
	last := g.lastInput
	for _, kind := range []fego.EventKind{fego.Paint, fego.Resize, fego.Focus, fego.AccessQuery} {
		a.idleEvent(fego.Event{Kind: kind})
	}
	if a.checkIdleLock(last.Add(59*time.Second), false) != time.Second || g.locked {
		t.Fatal("background events changed the deadline")
	}
	cancelled := false
	a.scriptBatch = &scriptBatch{running: true, cancel: func() { cancelled = true }}
	epoch := g.record.Epoch
	a.checkIdleLock(last.Add(time.Minute), false)
	if !g.locked || !cancelled || g.record.Epoch == epoch {
		t.Fatal("idle timeout did not trigger the application lock")
	}
	for _, kind := range []fego.EventKind{fego.Focus, fego.KeyDown} {
		g.lastInput = now.Add(-time.Hour)
		g.switchLock(false)
		if a.idleEvent(fego.Event{Kind: fego.Focus, Focused: true}) {
			t.Fatal("relocked immediately after unlock")
		}
		g.lastInput = now.Add(-time.Hour)
		a.Event(fego.Event{Kind: kind, Focused: true})
		if !g.locked {
			t.Fatal("late event bypassed auto-lock")
		}
	}
}

func TestUnlockScreenPasswordRow(t *testing.T) {
	g, err := newGuard(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const password = "fixture-pass"
	if err := g.change("", password, false); err != nil {
		t.Fatal(err)
	}
	g.locked = true
	a := &workspace{guard: g}
	doc := a.unlockScreen()
	host := &historyTestHost{Tester: &ui.Tester{Document: doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1.5}}
	view := doc.Mount(host)
	a.lockView = view
	defer view.Close()
	frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	act := func(label, action, value string) {
		t.Helper()
		n := host.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		frame()
	}
	frame()
	view.Event(fego.Event{Kind: fego.KeyDown, Key: "Tab"})
	frame()
	field, eye, enter := host.node("主密码"), host.node("显示密码"), host.node("进入")
	sameCenter := func(left, right fego.AccessNode) bool {
		diff := left.Bounds.Min.Y + left.Bounds.Max.Y - right.Bounds.Min.Y - right.Bounds.Max.Y
		return diff >= -1 && diff <= 1
	}
	if !field.Focused || !enter.Disabled || field.Parent != eye.Parent || field.Parent != enter.Parent ||
		field.Bounds.Max.X > eye.Bounds.Min.X || eye.Bounds.Max.X > enter.Bounds.Min.X ||
		!sameCenter(field, eye) || !sameCenter(field, enter) {
		t.Fatalf("password input and its two buttons must share one row: %+v, %+v, %+v", field, eye, enter)
	}
	act("主密码", "setValue", "incorrect")
	act("显示密码", "press", "")
	if host.node("主密码").Value != "incorrect" || host.node("隐藏密码").ID == 0 {
		t.Fatal("eye did not reveal the password")
	}
	act("隐藏密码", "press", "")
	if host.node("主密码").Value == "incorrect" || !host.node("主密码").Focused {
		t.Fatal("eye did not restore masking and input focus")
	}
	act("进入", "press", "")
	if !g.locked || host.node("主密码错误").ID == 0 || host.node("主密码").Value != "" || !host.node("进入").Disabled {
		t.Fatal("failed unlock must clear and remask the password")
	}
	handoff, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer handoff.Close()
	a.restartHandoff = handoff
	act("主密码", "setValue", password)
	act("进入", "press", "")
	if !g.locked {
		t.Fatal("workspace accepted the password before restart handoff completed")
	}
	a.restartHandoff = nil
	act("主密码", "focus", "")
	view.Event(fego.Event{Kind: fego.KeyDown, Key: "Enter"})
	if g.locked {
		t.Fatal("Enter did not unlock the workspace")
	}
}

func TestUnlockScreenFollowsApplicationTheme(t *testing.T) {
	for _, name := range []string{"light", "dark", "warm-paper"} {
		t.Run(name, func(t *testing.T) {
			a := &workspace{guard: &appGuard{}, cfg: Settings{Theme: name}}
			view := ui.NewDocumentTester(a.unlockScreen(), minWindowWidth, minWindowHeight)
			defer view.Close()
			theme := a.cfg.colorTheme()
			idle := view.Snapshot()
			if got, want := idle.RGBAAt(0, 0), theme.Background; got != want {
				t.Fatalf("lock screen background is %v, want %v", got, want)
			}
			view.Key("Tab", false, false)
			focused := view.Snapshot()
			view.Key("Tab", false, false)
			blurred := view.Snapshot()
			x := view.Width / 2
			for y := range view.Height {
				if focused.RGBAAt(x, y) == theme.Ring {
					if idle.RGBAAt(x, y) != theme.Raised || blurred.RGBAAt(x, y) != theme.Raised || focused.RGBAAt(x, y-1) != theme.Background {
						t.Fatal("password focus must use only the existing edge and disappear on blur")
					}
					return
				}
			}
			t.Fatal("missing password focus outline")
		})
	}
}

func TestHostRouteFieldsUseSeparateRows(t *testing.T) {
	a := &workspace{}
	f := a.newHostFormOptions(Profile{Protocol: "SSH"}, nil)
	f.update("SSH", "auto")
	view := ui.NewTester(ui.Column(f.general, f.route).Width(600), 640, 280)
	defer view.Close()
	proxy, jump := f.proxy.Bounds(), f.jump.Bounds()
	if jump.Y <= proxy.Y+proxy.H || proxy.H <= 0 || jump.X != proxy.X || jump.W != proxy.W {
		t.Fatalf("route settings should use separate full-width rows: %v, %v", proxy, jump)
	}
}

func TestSavedJumpAddressCanBeKeptOrRemoved(t *testing.T) {
	a := &workspace{}
	p := Profile{Name: "target", Protocol: "SSH", Auth: "auto", Jump: "bastion-alias"}
	f := a.newHostFormOptions(p, []Profile{{Name: "saved-hop", Protocol: "SSH", Address: "localhost"}})
	check := func(auth, address, host string) {
		t.Helper()
		f.update("SSH", auth)
		h := Profile{Protocol: "SSH", Auth: auth}
		f.collect(&h)
		if h.Jump != address || h.JumpHost != host {
			t.Fatalf("%s: jump address %q and host %q, want %q and %q", auth, h.Jump, h.JumpHost, address, host)
		}
	}
	check("auto", p.Jump, "")
	check("openssh", p.Jump, "")
	f.systemJump.SetSelected(0)
	check("openssh", "", "")
	f.jump.SetSelected(1)
	check("auto", "", "saved-hop")
	f.jump.SetSelected(0)
	check("auto", "", "")
}

func TestHostOTPActionIconsAlign(t *testing.T) {
	for _, scale := range []float32{1, 1.5} {
		a := &workspace{}
		f := a.newHostFormOptions(Profile{Protocol: "SSH"}, nil)
		host := &historyTestHost{Tester: &ui.Tester{
			Document: ui.View(f.authAdvanced.Width(400)), Width: int(420 * scale), Height: int(500 * scale), Scale: scale,
		}}
		view := host.Document.Mount(host)
		view.Event(fego.Event{Kind: fego.Paint})
		field := host.node("一次性验证码（TOTP / HOTP）").Bounds
		right := field.Max.X
		for _, label := range []string{"显示验证码种子", "读取二维码", "粘贴验证码种子"} {
			button := host.node(label).Bounds
			if field.Empty() || button.Empty() || button.Min.X < right ||
				button.Min.Y+button.Max.Y != field.Min.Y+field.Max.Y {
				t.Errorf("scale %.1f: %s is not aligned to the right of the OTP field: %v and %v", scale, label, button, field)
			}
			right = button.Max.X
		}
		view.Close()
	}
}

func TestHostFormSSHAlgorithmInput(t *testing.T) {
	const algorithms = "curve25519-sha256,aes256-gcm@openssh.com"
	for _, tc := range []struct {
		name, oldMode, oldAlgorithms, prefill, input, mode, algorithms string
		invalid                                                        bool
	}{
		{"new host", "", "", "", " ", "默认", "", false},
		{"saved default", "默认", "", "", "", "默认", "", false},
		{"saved compat", "兼容", "", "compat", "compat", "兼容", "", false},
		{"enable compat", "", "", "", " COMPAT ", "兼容", "", false},
		{"saved custom", "自定义", algorithms, algorithms, algorithms, "自定义", algorithms, false},
		{"clear custom", "自定义", algorithms, algorithms, "", "默认", "", false},
		{"unknown algorithm", "", "", "", "unknown-algorithm", "自定义", "unknown-algorithm", true},
		{"only separators", "", "", "", ", ,", "自定义", ", ,", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &workspace{}
			f := a.newHostFormOptions(Profile{Protocol: "SSH", AlgorithmMode: tc.oldMode, Algorithms: tc.oldAlgorithms}, nil)
			if got := f.algorithm.Text(); got != tc.prefill {
				t.Fatalf("prefill = %q, want %q", got, tc.prefill)
			}
			f.algorithm.SetText(tc.input)
			p := Profile{Protocol: "SSH", Auth: "auto"}
			f.collect(&p)
			if p.AlgorithmMode != tc.mode || p.Algorithms != tc.algorithms {
				t.Fatalf("saved mode %q and algorithms %q, want %q and %q", p.AlgorithmMode, p.Algorithms, tc.mode, tc.algorithms)
			}
			if err := p.validateOptions(); (err != nil) != tc.invalid {
				t.Fatalf("option validation returned %v, invalid = %t", err, tc.invalid)
			}
		})
	}
}

func TestDeleteSharedCredentialInUse(t *testing.T) {
	removed := sharedCredential{ID: rand.Text(), User: "deploy", Secret: rand.Text()}
	other := sharedCredential{ID: rand.Text(), User: "sam", Secret: rand.Text()}
	otp, pass := rand.Text(), rand.Text()
	p := Profile{Credential: removed.ID, User: "legacy", Secret: pass, OTPRef: otp}
	cfg := Settings{Credentials: []sharedCredential{removed, other}, Hosts: []Profile{p, {Credential: other.ID}, {Secret: pass}}}
	var keys []string
	next, err := deleteSharedCredential(cfg, removed, func(k string) error { keys = append(keys, k); return nil })
	if err != nil || !slices.Equal(keys, []string{"password-" + removed.Secret}) || !slices.Equal(next.Credentials, []sharedCredential{other}) {
		t.Fatalf("unexpected keyring scope %v: %v", keys, err)
	}
	want := p
	want.User = "deploy"
	want.Credential = ""
	want.Secret = ""
	if next.Hosts[0] != want || !slices.Equal(next.Hosts[1:], cfg.Hosts[1:]) || cfg.Hosts[0] != p {
		t.Fatal("incorrect host changes", next.Hosts)
	}
	if _, err := deleteSharedCredential(cfg, removed, func(string) error { return errors.New("keyring locked") }); err == nil {
		t.Fatal("ignored locked keyring")
	}
}

func TestSharedUserInHostForm(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &workspace{cfg: Settings{Credentials: []sharedCredential{{Name: "Team", ID: rand.Text(), User: "deploy"}, {Name: "Office", ID: rand.Text(), User: "operator"}}}}
	a.doc = ui.View(ui.Box())
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1120, Height: 800, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	choose := func(name string) {
		t.Helper()
		for _, label := range []string{"登录凭证", name} {
			node := host.node(label)
			if node.ID == 0 {
				t.Fatalf("missing choice %q", label)
			}
			view.Event(fego.Event{Kind: fego.AccessAction, Action: "press", AccessID: node.ID})
			frame()
		}
	}
	check := func(user string, locked bool) {
		t.Helper()
		n := host.node("用户名")
		if n.ID == 0 || n.Value != user || n.Disabled != locked {
			t.Fatalf("username %q, disabled %t, want %q, %t", n.Value, n.Disabled, user, locked)
		}
	}
	p := Profile{Name: "example", Address: "localhost", Port: 22, Protocol: "SFTP", Auth: "password", User: "personal"}
	a.hostForm(-1, p)
	frame()
	check("personal", false)
	choose("Team")
	check("deploy", true)
	choose("Office")
	check("operator", true)
	choose("密码")
	check("personal", false)
	a.doc.CloseDialog()
	p.Credential = a.cfg.Credentials[0].ID
	a.hostForm(0, p)
	frame()
	check("deploy", true)
}

func TestSFTPHostDoubleClick(t *testing.T) {
	if protocols[len(protocols)-1] != "SFTP" || ports["SFTP"] != 22 {
		t.Fatal("SFTP should be the last option and use port 22")
	}
	for _, protocol := range []string{"SFTP", "FTP"} {
		for _, source := range []string{"panel", "credentials"} {
			t.Run(protocol+"/"+source, func(t *testing.T) {
				c := sharedCredential{ID: rand.Text(), Name: "Team", Secret: rand.Text()}
				p := Profile{Name: "Files", Address: "localhost", Port: ports[protocol], Protocol: protocol, Credential: c.ID}
				a := &workspace{cfg: Settings{Hosts: []Profile{p}, Credentials: []sharedCredential{c}}, hostPanelOpen: true}
				a.build()
				a.buildControlPanel()
				// Reopen an existing file view to test the actual UI dispatch without a network request.
				key := fileSession{profile: p}
				b := &browser{app: a, fileSession: key, dir: "/remote"}
				b.initUI()
				a.fileViews = map[fileSession]*browser{key: b}
				root := a.buildHostRow(0)
				if source == "credentials" {
					root = a.sharedCredentials()
				}
				doc := ui.View(root)
				h := &historyTestHost{Tester: &ui.Tester{Document: doc, Width: 640, Height: 400, Scale: 1}}
				view := doc.Mount(h)
				defer view.Close()
				view.Event(fego.Event{Kind: fego.Paint})
				node := h.node(p.Name)
				if node.ID == 0 {
					t.Fatal("host row missing")
				}
				at := node.Bounds.Min.Add(node.Bounds.Size().Div(2))
				click := func() {
					for _, kind := range []fego.EventKind{fego.PointerDown, fego.PointerUp} {
						view.Event(fego.Event{Kind: kind, X: float32(at.X), Y: float32(at.Y), Button: 1})
					}
				}
				click()
				if a.fileView != nil || len(a.tabs) != 0 {
					t.Fatal("single click connected")
				}
				click()
				if a.fileView != b || !a.filesExpanded || !a.hostsCollapsed || len(a.tabs) != 0 {
					t.Fatal("double click did not open file panel")
				}
			})
		}
	}
}

func TestHostCredentialUsageList(t *testing.T) {
	c := sharedCredential{ID: rand.Text(), Name: "Deployment", User: "deploy", Secret: rand.Text()}
	h := Profile{Name: "build-host", Credential: c.ID, Protocol: "SSH", Address: "localhost", Port: 22}
	a := &workspace{cfg: Settings{Credentials: []sharedCredential{c}, Hosts: []Profile{h}}}
	a.loginCard = ui.Box(a.sharedCredentials()).FillWidth()
	a.doc = ui.View(a.loginCard)
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 740, Height: 420, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	check := func(linked, canForget bool) {
		t.Helper()
		view.Event(fego.Event{Kind: fego.Paint})
		if (host.node(h.Name).ID != 0) != linked || (host.node("暂无主机应用凭证记录").ID != 0) == linked || host.node("编辑主机").ID != 0 {
			t.Fatalf("wrong host usage for linked=%t", linked)
		}
		action := host.node("忘记主机登录凭证")
		if action.ID == 0 || action.Disabled == canForget {
			t.Fatalf("wrong forget availability for linked=%t", linked)
		}
	}
	check(true, true)
	p := &a.cfg.Hosts[0]
	p.Credential = ""
	p.Secret = rand.Text()
	p.OTPRef = rand.Text()
	a.refreshHostLogins()
	check(false, true)
	p.Secret, p.OTPRef = "", ""
	a.refreshHostLogins()
	check(false, false)
}

func TestDetachLegacySharedPassword(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	c := sharedCredential{ID: rand.Text(), Name: "Team", User: "deploy", Secret: rand.Text()}
	old := Profile{Name: "host", Address: "localhost", User: c.User, Protocol: "SSH", Port: 22, Credential: c.ID, Secret: c.Secret}
	host := old
	host.Credential, host.Secret = "", ""
	if err := saveHostSecrets(old, &host, "", "", false, false); err != nil || host.Secret != "" {
		t.Fatal("the detached host inherited the shared password", err)
	}
	if err := keyring.Set(credentialsService, "password-"+c.Secret, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := saveSettings(Settings{Hosts: []Profile{host}, Credentials: []sharedCredential{c}}); err != nil {
		t.Fatal(err)
	}
	releaseHostSecrets(old, host)
	if password, err := keyring.Get(credentialsService, "password-"+c.Secret); err != nil || password != "fixture" {
		t.Fatal("detaching the host affected the shared password", err)
	}
}

func TestGeneralAndSecuritySettingsLayout(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	g, err := newGuard(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &workspace{w: &fego.Window{}, guard: g}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		v.Event(fego.Event{Kind: fego.Paint})
		a.layoutTerminal()
		v.Event(fego.Event{Kind: fego.Paint})
	}
	checkPair := func(left, right string) {
		t.Helper()
		l, r := h.node(a.tr(left)).Bounds, h.node(a.tr(right)).Bounds
		if l.Empty() || r.Empty() || l.Max.X >= r.Min.X || (l.Min.Y+l.Max.Y-r.Min.Y-r.Max.Y > 1 || r.Min.Y+r.Max.Y-l.Min.Y-l.Max.Y > 1) {
			t.Fatalf("settings pair %s %s: %v %v", left, right, l, r)
		}
	}
	for _, language := range []string{"zh-CN", "en", "zh-TW"} {
		a.cfg.Language = language
		a.generalSettings()
		frame()
		windows := []string{"启动后窗口", "GPU呈现", "分辨率"}
		if runtime.GOOS == "linux" {
			windows = append(windows, "窗口系统")
		}
		previousBottom := 0
		for _, label := range windows {
			bounds := h.node(a.tr(label)).Bounds
			if bounds.Empty() || bounds.Min.Y < previousBottom {
				t.Fatalf("window setting %q is not on its own row: %v", label, bounds)
			}
			previousBottom = bounds.Max.Y
		}
		if h.node("CPU").ID != 0 || h.node("GPU").ID != 0 {
			t.Fatal("unexpected rendering mode label")
		}
		a.securityPage()
		frame()
		checkPair("主密码", "系统解锁")
		checkPair("记录会话连接历史", "查看会话历史")
		title, body := h.node(a.tr("登录凭证")).Bounds, h.node(a.tr("共享登录凭证")).Bounds
		if title.Empty() || body.Empty() || title.Max.Y >= body.Min.Y {
			t.Fatal("missing credentials section heading")
		}
	}
}

func TestPrivateKeyPassphraseVisibility(t *testing.T) {
	a := &workspace{}
	a.doc = ui.View(ui.Box())
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 960, Height: 700, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	act := func(label, action, text string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: text})
		frame()
	}
	a.keyForm(nil)
	frame()
	act("原私钥口令", "setValue", "test123")
	if h.node("原私钥口令").Value != "•••••••" {
		t.Fatal("passphrase should start hidden")
	}
	act("显示私钥口令", "press", "")
	if h.node("原私钥口令").Value != "test123" {
		t.Fatal("passphrase not revealed")
	}
	act("隐藏私钥口令", "press", "")
	if h.node("原私钥口令").Value != "•••••••" {
		t.Fatal("passphrase not hidden")
	}
	a.doc.CloseDialog()
	a.keyForm(nil)
	frame()
	if h.node("显示私钥口令").ID == 0 || h.node("原私钥口令").Value != "" {
		t.Fatal("reopening retained prior passphrase or visibility")
	}
}
