package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

const completionPage = 7

type commandCandidate struct{ text, detail string }

var commandCatalog = []commandCandidate{
	{"apt", "管理软件包"}, {"apt update", "刷新软件包索引"}, {"apt upgrade", "升级软件包"},
	{"apt install", "安装软件包"}, {"apt remove", "移除软件包"}, {"apt search", "搜索软件包"},
	{"brew", ""}, {"brew update", ""}, {"brew install", ""}, {"cat", ""}, {"cd", ""},
	{"chmod", ""}, {"chown", ""}, {"clear", ""}, {"cp", ""}, {"curl", ""},
	{"docker", ""}, {"docker compose", ""}, {"docker compose up -d", ""},
	{"docker compose down", ""}, {"docker ps", ""}, {"docker logs", ""},
	{"find", ""}, {"ls", ""}, {"git", ""}, {"git status", ""}, {"git log --oneline", ""},
	{"git diff", ""}, {"git pull", ""}, {"git switch", ""}, {"git add", ""}, {"git commit", ""},
	{"go", ""}, {"go build", ""}, {"go test ./...", ""}, {"grep", ""}, {"ip", ""},
	{"journalctl", ""}, {"kubectl", ""}, {"kubectl get pods", ""}, {"mkdir", ""},
	{"mv", ""}, {"npm", ""}, {"npm install", ""}, {"npm run dev", ""}, {"npm run build", ""},
	{"ping", ""}, {"pwd", ""}, {"python3", ""}, {"rm", ""}, {"rsync", ""}, {"scp", ""},
	{"ssh", ""}, {"sudo", "以其他用户身份运行命令"}, {"sudoedit", "编辑文件"},
	{"sudoreplay", "回放 sudo 会话"}, {"sulogin", "单用户登录"}, {"sum", "计算文件校验和"},
	{"supervisorctl", "管理 Supervisor 服务"}, {"supervisord", "启动 Supervisor"},
	{"systemctl", ""}, {"systemctl status", ""}, {"tail", ""}, {"tar", ""}, {"tmux", ""}, {"uname", ""},
	{"Get-ChildItem", ""}, {"Get-Content", ""}, {"Get-Location", ""}, {"Get-Process", ""},
	{"Set-Location", ""}, {"Get-Service", ""}, {"winget", ""}, {"winget search", ""}, {"winget install", ""},
}

type completionSecret struct{ ref, name, user string }

type terminalCompletion struct {
	prompt, query, ghost string
	origin               term.Point
	localPasswordPrompt  term.Point
	cursor               term.Cursor
	items                []commandCandidate
	selected             int
	paused, editing      bool
	navigated, sudo      bool
	loading              bool
	attempt              uint64
	passwords            []completionSecret
	keys                 map[string]bool
}

func (s *terminalCompletion) visible() bool { return len(s.items) != 0 || len(s.passwords) != 0 }

func completeCommand(query string, installed []string) []commandCandidate {
	prefix, lookup := "", query
	if rest, ok := strings.CutPrefix(query, "sudo "); ok {
		prefix, lookup = "sudo ", rest
	}
	if strings.TrimSpace(lookup) == "" && prefix == "" {
		return nil
	}
	var result []commandCandidate
	add := func(text, detail string) bool {
		if len(result) >= 64 {
			return false
		}
		if strings.HasPrefix(text, lookup) && text != lookup && (prefix == "" || !strings.HasPrefix(text, "sudo")) {
			full := prefix + text
			if !slices.ContainsFunc(result, func(c commandCandidate) bool { return c.text == full }) {
				result = append(result, commandCandidate{full, detail})
			}
		}
		return true
	}
	for _, item := range commandCatalog {
		if !add(item.text, item.detail) {
			return result
		}
	}
	addCommonCompletions(lookup, add)
	if !strings.ContainsRune(lookup, ' ') {
		for _, name := range installed[sort.SearchStrings(installed, lookup):] {
			if !strings.HasPrefix(name, lookup) || !add(name, "") {
				break
			}
		}
	}
	return result
}

func (a *workspace) readCompletionCommands() {
	if a.completionIndexStarted || a.app == nil {
		return
	}
	a.completionIndexStarted = true
	go func() {
		var names []string
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if !filepath.IsAbs(dir) || len(names) >= 4096 {
				continue
			}
			f, err := os.Open(dir)
			if err != nil {
				continue
			}
			for len(names) < 4096 {
				entries, readErr := f.ReadDir(128)
				for _, e := range entries {
					name := e.Name()
					if runtime.GOOS == "windows" {
						ext := filepath.Ext(name)
						if !slices.Contains([]string{".exe", ".cmd", ".bat", ".ps1"}, strings.ToLower(ext)) || e.IsDir() {
							continue
						}
						name = strings.TrimSuffix(name, ext)
					} else if e.Type()&os.ModeSymlink == 0 {
						info, err := e.Info()
						if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
							continue
						}
					}
					// Inserting a name must be literal in a shell command line.
					if name != "apt-get" && name != "" && strings.IndexFunc(name, func(r rune) bool {
						return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_.+-", r)
					}) < 0 {
						names = append(names, name)
					}
				}
				if readErr != nil {
					break
				}
			}
			f.Close()
		}
		slices.Sort(names)
		names = slices.Compact(names)
		a.post(func() {
			a.completionIndex = names
			if a.active != nil && a.active.profile == nil && a.active.term != nil && a.completionOwner == nil {
				a.active.term.completionOutput()
			}
		})
	}()
}

func (t *terminalTab) completionAllowed() bool {
	if t.a == nil || t.tab == nil || !t.a.cfg.Terminal.Completion || t.link == nil || t.ended || !t.active() ||
		t.a.isLocked() || t.a.doc == nil || t.a.doc.OverlayOpen() || t.screen.Modes().AltScreen {
		return false
	}
	p := t.tab.profile
	return p == nil || p.Protocol == "SSH"
}

func (t *terminalTab) completionLine() (term.Cursor, string, bool) {
	c := t.screen.Cursor()
	_, rows := t.screen.Size()
	if t.screen.ViewOffset() != 0 || c.Y >= rows || c.X > 4096 {
		return c, "", false
	}
	// Row.Used can include cells that readline erased or overwrote with spaces.
	row := t.screen.Row(c.Y)
	if c.X < row.Used {
		for _, cell := range row.Cells[c.X:row.Used] {
			if cell.R != 0 && cell.R != ' ' || cell.Attr&term.WideTail != 0 {
				return c, "", false
			}
		}
	}
	b, ok := t.screen.AppendCellText(nil, c.Y, 0, c.X)
	return c, string(b), ok
}

func (t *terminalTab) completionInput(input []byte) {
	if !t.completionAllowed() || len(input) == 0 {
		return
	}
	s := t.completion
	if s == nil {
		s = &terminalCompletion{}
		t.completion = s
	}
	if s.localPasswordPrompt.Line != 0 {
		s.sudo, s.paused = false, true
		t.hideCompletion()
		return
	}
	if !t.canSendSnippet() {
		if s.sudo {
			s.sudo, s.loading = false, false
			t.hideCompletion()
		}
		return
	}
	bracketedPaste := bytes.HasPrefix(input, []byte("\x1b[200~")) && bytes.HasSuffix(input, []byte("\x1b[201~"))
	if !bracketedPaste && bytes.ContainsAny(input, "\r\n") {
		cursor, line, ok := t.completionLine()
		cmd := strings.TrimSpace(strings.TrimPrefix(line, s.prompt))
		fields := strings.Fields(cmd)
		s.sudo = ok && s.editing && t.screen.LineNumber(cursor.Y) == s.origin.Line &&
			strings.HasPrefix(line, s.prompt) && sudoProcess(fields)
		s.editing, s.paused = false, false
		t.hideCompletion()
		return
	}
	if bytes.ContainsAny(input, "\x03\x1a") {
		s.editing, s.sudo = false, false
		t.hideCompletion()
		return
	}
	// Nonprinting keys can hand editing back to the shell. Wait for the next
	// ordinary edit before presenting another suggestion.
	if !bracketedPaste && (bytes.Equal(input, []byte{'\t'}) || len(input) > 1 && input[0] == '\x1b') {
		s.paused = true
		t.hideCompletion()
		return
	}
	if len(input) == 1 && input[0] < ' ' && input[0] != '\b' {
		return
	}
	if !s.editing {
		c, prompt, ok := t.completionLine()
		marker := strings.TrimRight(prompt, " ")
		end, _ := utf8.DecodeLastRuneInString(marker)
		if !ok || end == 0 || !strings.ContainsRune("$#>%❯➜", end) {
			return
		}
		s.prompt, s.origin = prompt, t.screen.PointAt(term.Position{Row: c.Y, Column: c.X})
		s.editing = true
		if t.tab.profile == nil {
			t.a.readCompletionCommands()
		}
	}
	s.paused, s.sudo = bracketedPaste, false
	t.hideCompletion()
}

func (t *terminalTab) completionOutput() {
	s := t.completion
	if !t.completionAllowed() {
		return
	}
	local := t.tab.profile == nil
	if s == nil {
		link, ok := t.link.(*lineLink)
		if !local || !ok || link.passwordReady == nil || !t.startsWithSudoPrompt() {
			return
		}
	}
	cursor, line, ok := t.completionLine()
	if !ok {
		t.hideCompletion()
		return
	}
	if sudoPasswordPrompt(line) {
		if local {
			t.offerLocalCompletionPasswords(cursor, line)
			return
		}
		if s == nil || !s.sudo || t.canSendSnippet() || s.paused {
			t.hideCompletion()
		} else if len(s.passwords) == 0 {
			s.passwords = t.savedCompletionPasswords()
			if len(s.passwords) > 0 {
				s.cursor = cursor
				t.showCompletion()
			}
		}
		return
	}
	if s == nil {
		return
	}
	s.localPasswordPrompt = term.Point{}
	if len(s.passwords) != 0 {
		s.loading, s.sudo = false, false
		t.hideCompletion()
	}
	if !s.editing || s.paused || !t.canSendSnippet() {
		if s.visible() {
			t.hideCompletion()
		}
		return
	}
	if t.screen.LineNumber(cursor.Y) != s.origin.Line || !strings.HasPrefix(line, s.prompt) {
		s.editing = false
		t.hideCompletion()
		return
	}
	query := line[len(s.prompt):]
	if query == s.query && s.visible() {
		return
	}
	var installed []string
	if t.tab.profile == nil {
		installed = t.a.completionIndex
	}
	items := completeCommand(query, installed)
	if len(items) == 0 {
		t.hideCompletion()
		return
	}
	s.query, s.cursor, s.items = query, cursor, items
	s.selected, s.navigated = 0, false
	t.showCompletion()
}

func (t *terminalTab) startsWithSudoPrompt() bool {
	c := t.screen.Cursor()
	_, rows := t.screen.Size()
	if t.screen.ViewOffset() != 0 || c.Y >= rows || c.X < len("[sudo]") {
		return false
	}
	cells := t.screen.Row(c.Y).Cells
	if len(cells) < len("[sudo") {
		return false
	}
	for i, r := range "[sudo" {
		if unicode.ToLower(cells[i].R) != r {
			return false
		}
	}
	return true
}

func (t *terminalTab) offerLocalCompletionPasswords(cursor term.Cursor, line string) {
	link, ok := t.link.(*lineLink)
	if !ok || link.passwordReady == nil {
		return
	}
	s := t.completion
	if s == nil {
		s = &terminalCompletion{}
		t.completion = s
	}
	at := t.screen.PointAt(term.Position{Row: cursor.Y, Column: cursor.X})
	if s.localPasswordPrompt == at {
		return
	}
	t.hideCompletion()
	s.localPasswordPrompt, s.sudo, s.paused, s.editing = at, false, false, false
	show := func() {
		s.passwords = t.savedCompletionPasswords()
		if len(s.passwords) > 0 {
			s.sudo, s.cursor = true, cursor
			t.showCompletion()
		}
	}
	if link.passwordReady() {
		show()
		return
	}
	if t.a.app != nil && t.a.w != nil {
		// A prompt can be drawn just before sudo finishes disabling echo.
		t.a.w.After(60*time.Millisecond, func() {
			if t.completion != s || s.localPasswordPrompt != at || s.paused ||
				!t.a.focused || !t.completionAllowed() || t.link != link {
				return
			}
			now, text, ok := t.completionLine()
			if ok && text == line && t.screen.PointAt(term.Position{Row: now.Y, Column: now.X}) == at && link.passwordReady() {
				cursor = now
				show()
			}
		})
	}
}

func sudoPasswordPrompt(line string) bool {
	line = strings.TrimSpace(strings.ToLower(line))
	return (strings.HasPrefix(line, "[sudo]") || strings.HasPrefix(line, "[sudo:")) &&
		(strings.HasSuffix(line, ":") || strings.HasSuffix(line, "：")) &&
		(strings.Contains(line, "password") || strings.Contains(line, "密码") || strings.Contains(line, "密碼"))
}

func (t *terminalTab) savedCompletionPasswords() []completionSecret {
	if p := t.tab.profile; p != nil {
		p := t.a.cfg.currentHostLogin(*p)
		login, err := t.a.cfg.credentialProfile(p)
		if err != nil || !safeID(login.Secret) {
			return nil
		}
		name := p.Name
		for _, c := range t.a.cfg.Credentials {
			if c.ID == p.Credential {
				name = c.Name
				break
			}
		}
		return []completionSecret{{login.Secret, name, login.User}}
	}
	link, ok := t.link.(*lineLink)
	if !ok || link.passwordReady == nil {
		return nil
	}
	var choices []completionSecret
	for _, c := range t.a.cfg.Credentials {
		if safeID(c.Secret) {
			choices = append(choices, completionSecret{c.Secret, c.Name, c.User})
		}
	}
	return choices
}

func (t *terminalTab) hideCompletion() {
	s := t.completion
	if s != nil {
		s.loading = false
		if s.ghost != "" && s.cursor.Y < len(t.rows) {
			t.rows[s.cursor.Y].element.Refresh()
		}
		s.items, s.passwords, s.ghost, s.selected, s.navigated = nil, nil, "", 0, false
		s.query = ""
	}
	if t.a != nil && t.a.completionOwner == t {
		t.a.completionOwner = nil
		t.a.completionCard = nil
		t.a.completionLayer.Children().Hidden(true)
	}
}

func (t *terminalTab) acceptCompletion(word bool) {
	s := t.completion
	if len(s.passwords) != 0 {
		t.acceptCompletionPassword()
		return
	}
	cursor, line, ok := t.completionLine()
	if !ok || cursor != s.cursor || line != s.prompt+s.query {
		t.hideCompletion()
		return
	}
	suffix := strings.TrimPrefix(s.items[s.selected].text, s.query)
	if word {
		if i := strings.IndexFunc(strings.TrimLeft(suffix, " "), unicode.IsSpace); i >= 0 {
			suffix = suffix[:i+len(suffix)-len(strings.TrimLeft(suffix, " "))]
		}
	}
	t.send([]byte(suffix))
	s.paused = !word
}

func (t *terminalTab) acceptCompletionPassword() {
	s := t.completion
	if s.loading {
		return
	}
	secret := s.passwords[s.selected]
	cursor, prompt, ok := t.completionLine()
	if !ok || !sudoPasswordPrompt(prompt) {
		t.hideCompletion()
		return
	}
	s.loading = true
	s.attempt++
	attempt := s.attempt
	row := t.screen.Row(cursor.Y).ID
	t.showCompletion()
	var check func() bool
	if t.tab.profile == nil {
		check = t.link.(*lineLink).passwordReady
	}
	go func() {
		var value string
		err := errors.New("密码提示已失效")
		if check == nil || check() {
			value, err = keyring.Get(credentialsService, "password-"+secret.ref)
			if err == nil && (value == "" || strings.IndexFunc(value, unicode.IsControl) >= 0) {
				err = errors.New("无法填入此密码")
			}
		}
		t.a.post(func() {
			if t.completion != s || !s.loading || s.attempt != attempt {
				return
			}
			now, line, ok := t.completionLine()
			if !s.sudo || !t.completionAllowed() || !ok || now != cursor || prompt != line ||
				t.screen.Row(now.Y).ID != row || !slices.Contains(t.savedCompletionPasswords(), secret) {
				t.hideCompletion()
				return
			}
			s.loading, s.sudo = false, false
			t.hideCompletion()
			if err != nil || check != nil && !check() {
				t.a.notice("无法填入此密码")
				return
			}
			if t.queueInput([]byte(value + "\r")) {
				t.redactCompletionOutput = true
			}
		})
	}()
}

func (t *terminalTab) completionKey(e fego.Event) bool {
	s := t.completion
	if s == nil {
		return false
	}
	if e.Kind == fego.KeyUp && s.keys[e.Key] {
		delete(s.keys, e.Key)
		return true
	}
	if e.Kind != fego.KeyDown || !s.visible() || !t.completionAllowed() {
		return false
	}
	if e.Shift || e.Super || (e.Control || e.Alt) && e.Key != "ArrowRight" {
		return false
	}
	accept := func(word bool) { t.acceptCompletion(word) }
	n := len(s.items) + len(s.passwords)
	switch e.Key {
	case "Tab":
		s.paused, s.loading = true, false
		t.hideCompletion()
		return false
	case "Escape":
		s.paused, s.loading = true, false
		t.hideCompletion()
	case "Enter":
		accept(false)
	case "ArrowRight":
		if len(s.items) == 0 {
			return false
		}
		accept(e.Alt || e.Control)
	case "End":
		if s.loading {
			break
		}
		if !s.navigated && len(s.items) != 0 {
			accept(false)
		} else {
			s.selected = n - 1
			t.showCompletion()
		}
	case "Home", "ArrowUp", "ArrowDown", "PageUp", "PageDown":
		if s.loading {
			break
		}
		s.navigated = true
		switch e.Key {
		case "Home":
			s.selected = 0
		case "ArrowUp":
			s.selected = max(0, s.selected-1)
		case "ArrowDown":
			s.selected = min(n-1, s.selected+1)
		case "PageUp":
			s.selected = max(0, s.selected-completionPage)
		case "PageDown":
			s.selected = min(n-1, s.selected+completionPage)
		}
		t.showCompletion()
	default:
		return false
	}
	if s.keys == nil {
		s.keys = make(map[string]bool)
	}
	s.keys[e.Key] = true
	return true
}

func (t *terminalTab) showCompletion() {
	a, s := t.a, t.completion
	if a.completionLayer == nil {
		return
	}
	n := len(s.items) + len(s.passwords)
	children := make([]*ui.Element, 0, min(completionPage, n)+2)
	if len(s.passwords) != 0 {
		heading := ui.Text(a.tr("已保存的密码")).Bold().FontSize(13).Grow(1)
		busy := ui.Box().Size(16, 16).Busy(s.loading).Hidden(!s.loading)
		children = append(children, ui.Row(heading, busy).Padding(0, 10).Height(24).FillWidth())
	}
	first := min(s.selected/completionPage*completionPage, max(0, n-completionPage))
	for i := first; i < min(first+completionPage, n); i++ {
		var name, detail string
		if len(s.passwords) != 0 {
			name, detail = s.passwords[i].name, s.passwords[i].user
		} else {
			name, detail = s.items[i].text, a.tr(s.items[i].detail)
		}
		cells := []*ui.Element{ui.Text(name).FontSize(13).Grow(1).Clip(), ui.Text(detail).Muted().FontSize(12).Clip()}
		if len(s.passwords) != 0 {
			cells = append([]*ui.Element{sizedGlyph("keychain", 16)}, cells...)
		}
		row := ui.Row(cells...).
			Padding(0, 10).Gap(8).Height(28).Radius(5).FillWidth().OnClick(func() {
			if !s.loading {
				s.selected = i
				t.acceptCompletion(false)
			}
		})
		if i == s.selected {
			row.Background(a.cfg.colorTheme().Sidebar)
		}
		children = append(children, row)
	}
	if len(s.passwords) != 0 {
		children = append(children, ui.Text(a.tr("↑↓ 选择 · Enter 发送 · Esc 关闭")).Muted().FontSize(11).Padding(5, 10))
	}
	t.setCompletionGhost()
	a.completionOwner = t
	a.completionCard = ui.Card(children...).Gap(0).Padding(4).Radius(8).Clip().Label(a.tr("命令补全"))
	a.completionLayer.Children(a.completionCard).Hidden(false)
	a.layoutCompletion()
}

func (t *terminalTab) setCompletionGhost() {
	s := t.completion
	if len(s.items) == 0 {
		return
	}
	s.ghost = strings.TrimPrefix(s.items[s.selected].text, s.query)
	if s.cursor.Y < len(t.rows) {
		t.rows[s.cursor.Y].element.Refresh()
	}
}

func (a *workspace) layoutCompletion() {
	t := a.completionOwner
	if t == nil {
		return
	}
	if !t.completionAllowed() {
		t.hideCompletion()
		return
	}
	s := t.completion
	r, face := t.panel.Bounds(), t.fontStyle()
	if r.W <= 0 || r.H <= 0 {
		return
	}
	rightEdge := r.W
	if a.noteOwner == t.tab {
		rightEdge -= a.sessionNoteWidth(r.W)
	}
	w := min(420, rightEdge-16)
	h := float32(8 + 28*min(completionPage, len(s.items)+len(s.passwords)))
	if len(s.passwords) != 0 {
		h += 48
	}
	left := max(float32(8), min(rightEdge-w-8, termPad+float32(s.cursor.X*face.cellWidth)))
	top := termPad + float32((s.cursor.Y+1)*face.cellHeight)
	if top+h > r.H {
		top = max(0, top-float32(face.cellHeight)-h)
	}
	right := r.W - left - w
	geometry := ui.Rect{X: right, Y: top, W: w, H: h}
	if a.completionBounds != geometry || a.completionCard.Bounds().W != w {
		a.completionBounds = geometry
		a.completionLayer.Size(w+right, h+top).Padding(top, right, 0, 0)
		a.completionCard.Size(w, h)
	}
}

func (a *workspace) completionPointer(e fego.Event) bool {
	t := a.completionOwner
	if t == nil {
		return false
	}
	if e.Kind == fego.Focus && !e.Focused || e.Kind == fego.PointerCancel {
		t.completion.paused, t.completion.loading = true, false
		t.hideCompletion()
		return false
	}
	switch e.Kind {
	case fego.PointerDown, fego.PointerUp, fego.PointerMove, fego.Scroll:
	default:
		return false
	}
	scale := a.contentScale()
	r := a.completionCard.Bounds()
	x, y := e.X/scale, e.Y/scale
	if x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H {
		a.view.Event(e)
		return true
	}
	if e.Kind == fego.PointerDown || e.Kind == fego.Scroll {
		t.completion.paused, t.completion.loading = true, false
		t.hideCompletion()
	}
	return false
}

func (a *workspace) setCommandCompletion(on bool) {
	d := a.cfg.Terminal
	d.Completion = on
	a.saveDisplay(d)
}

// Local passwords can only be sent while sudo owns a no-echo terminal.
func sudoProcess(args []string) bool {
	return len(args) > 0 && filepath.Base(args[0]) == "sudo"
}
