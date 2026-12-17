package app

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
)

func TestAssistantSaveConnection(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	run := func(raw string) string {
		t.Helper()
		c, err := parseAssistantCall(raw)
		if err != nil {
			t.Fatal(raw, err)
		}
		v, err := a.runAssistantAction(c)
		if err != nil {
			t.Fatal(raw, err)
		}
		return v
	}
	run(`{"sshsail_tool":"create_host","host":"lab","address":"lab.example","user":"test","folder":"Team","keepalive":"30"}`)
	p := a.cfg.Hosts[a.cfg.hostIndex("lab")]
	if p.Port != 22 || p.Auth != "auto" || p.User != "test" || p.KeepAlive != 30 || p.Group != "Team" || len(a.tabs) != 0 {
		t.Fatal("incorrect defaults")
	}
	run(`{"sshsail_tool":"set_host_options","host":"lab","encoding":"GBK","transfer":"scp","keepalive":"0"}`)
	after := a.cfg.Hosts[a.cfg.hostIndex("lab")]
	p.Encoding, p.Transfer, p.KeepAlive = "GBK", "scp", 0
	if p != after {
		t.Fatal("unrelated field changed")
	}
	text := run(`{"sshsail_tool":"get_host_options","host":"lab"}`)
	if strings.Contains(text, "lab.example") || strings.Contains(text, "test") || !strings.Contains(text, "GBK") || !strings.Contains(text, "scp") {
		t.Fatal(text)
	}
	for _, proto := range []string{"Telnet", "VNC", "RDP", "Mosh", "FTP", "SFTP"} {
		run(`{"sshsail_tool":"create_host","host":"` + proto + `","protocol":"` + proto + `","address":"test.example"}`)
		if a.cfg.Hosts[a.cfg.hostIndex(proto)].Port != ports[proto] {
			t.Fatal(proto)
		}
	}
	for _, raw := range []string{
		`{"sshsail_tool":"create_host","host":"lab","address":"dup.example"}`,
		`{"sshsail_tool":"create_host","host":"test","address":"host:666"}`,
		`{"sshsail_tool":"create_host","host":"test","address":"test.example","folder":"missing"}`,
		`{"sshsail_tool":"rename_host","host":"lab","new_name":"dev"}`,
		`{"sshsail_tool":"set_host_options","host":"Telnet","transfer":"scp"}`,
		`{"sshsail_tool":"set_host_options","host":"FTP","encoding":"GBK"}`,
		`{"sshsail_tool":"set_host_options","host":"RDP","keepalive":"4"}`,
	} {
		c, err := parseAssistantCall(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.runAssistantAction(c); err == nil {
			t.Fatal("unexpected success", raw)
		}
	}
	a.tabs = []*tab{{profile: &p, term: &terminalTab{}}}
	if _, err := a.runAssistantAction(assistantCall{name: "rename_host", host: "lab", destination: "new"}); err == nil {
		t.Fatal("busy host renamed")
	}
	s, err := loadSettings()
	if err != nil || s.Hosts[s.hostIndex("lab")] != p || s.hostIndex("test") >= 0 {
		t.Fatal("invalid changes persisted", err)
	}
}

func TestAssistantHostOptionValidation(t *testing.T) {
	for _, raw := range []string{
		`{"sshsail_tool":"set_host_options","host":"db","address":"other.example"}`,
		`{"sshsail_tool":"set_host_options","host":"db","keepalive":"86401"}`,
		`{"sshsail_tool":"set_host_options","host":"db","encoding":"invalid"}`,
		`{"sshsail_tool":"set_host_options","host":"db","transfer":"ftp"}`,
		`{"sshsail_tool":"set_host_options","host":"db"}`,
		`{"sshsail_tool":"create_host","host":"db","address":"db.example","password":"anything"}`,
		`{"sshsail_tool":"create_host","host":"db","address":"db.example","port":"0"}`,
		`{"sshsail_tool":"create_host","host":"db","address":"db.example","protocol":"other"}`,
		`{"sshsail_tool":"rename_session","session":"1","new_name":"a\nb"}`,
		`{"sshsail_tool":"close_session","session":"1","more":true}`,
	} {
		if _, err := parseAssistantCall(raw); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestAssistantRenameHostLinks(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	old := a.cfg.Hosts[0]
	old.Secret = rand.Text()
	old.OTPRef = rand.Text()
	a.cfg.Hosts[0] = old
	a.cfg.Hosts = append(a.cfg.Hosts, Profile{Name: "hop", Protocol: "SSH", JumpHost: old.Name, Address: "hop.example", Port: 22})
	a.cfg.FileBookmarks = map[string][]string{old.bookmarkKey(): {"/tmp"}}
	a.cfg.MCP.Hosts = []string{mcpHostID(old)}
	a.cfg.SyncServices = []syncPrefs{{Kind: "SFTP", Server: Profile{Name: old.Name}}}
	if err := saveSettings(a.cfg); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(runningDataDir, notebookIndex)
	if _, err := changeNotes(file, func(l *noteLibrary) error {
		l.Notes = []libraryNote{{ID: rand.Text(), Title: "manual", Hosts: []string{old.Name}, Canvas: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.runAssistantAction(assistantCall{name: "rename_host", host: old.Name, destination: "stage"}); err != nil {
		t.Fatal(err)
	}
	s, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	next := old
	next.Name = "stage"
	if s.Hosts[0] != next || s.Hosts[1].JumpHost != next.Name || s.SyncServices[0].Server.Name != next.Name || !slices.Equal(s.MCP.Hosts, []string{mcpHostID(next)}) || !slices.Equal(s.FileBookmarks[next.bookmarkKey()], []string{"/tmp"}) || s.FileBookmarks[old.bookmarkKey()] != nil {
		t.Fatal("lost host references")
	}
	l, err := readNoteLibrary(file)
	if err != nil || !slices.Equal(l.Notes[0].Hosts, []string{"stage"}) {
		t.Fatal("note link lost", err)
	}
	other := next
	other.Name, other.Address = "other", "other.example"
	s.renameHostLinks(next, other, &l)
	if slices.Contains(s.MCP.Hosts, mcpHostID(other)) || s.FileBookmarks[other.bookmarkKey()] != nil {
		t.Fatal("permissions followed endpoint change")
	}
}

func TestAssistantSessionTargets(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	a.uiTyping = true
	a.openToolbox()
	newTab := func() *tab {
		x := &tab{title: "server", profile: &Profile{Name: "same", Protocol: "RDP"}}
		x.remote = &remoteTab{a: a, tab: x, panel: ui.Box(), cancel: func() {}}
		a.add(x)
		return x
	}
	left, right := newTab(), newTab()
	refs := map[string]assistantSession{}
	list, err := a.runAssistantAction(assistantCall{name: "list_sessions", sessions: refs})
	if err != nil || len(refs) != 2 || strings.Count(list, "same") != 2 || refs["2"].tab != left || refs["3"].tab != right {
		t.Fatal(list, err)
	}
	switchLeft := assistantCall{name: "switch_session", session: "2", sessions: refs}
	a.tabs[1], a.tabs[2] = right, left
	if _, err := a.runAssistantAction(switchLeft); err == nil {
		t.Fatal("stale session index accepted")
	}
	a.tabs[1], a.tabs[2] = left, right
	if _, err := a.runAssistantAction(switchLeft); err != nil || a.active != left || a.aiTarget != nil {
		t.Fatal(err)
	}
	if _, err := a.runAssistantAction(assistantCall{name: "rename_session", session: "2", sessions: refs, destination: "new title"}); err != nil || left.customTitle != "new title" || left.profile.Name != "same" || right.customTitle != "" {
		t.Fatal(err)
	}
	if _, err := a.runAssistantAction(assistantCall{name: "close_session", session: "2", sessions: refs}); err != nil || a.currentDialog() == nil || len(a.tabs) != 3 {
		t.Fatal(err)
	}
	a.doc.CloseDialog()
	if len(a.tabs) != 3 {
		t.Fatal("closed without confirmation")
	}
}

func TestAssistantSessionScope(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	x := &tab{title: "private command"}
	x.term = &terminalTab{a: a, tab: x, ctx: t.Context(), screen: term.New(80, 24, 0)}
	a.tabs = []*tab{x}
	a.active = x
	run := func(list bool) error {
		round := 0
		req := func(_ context.Context, h []chatTurn, _ *tokenUsage) (string, error) {
			round++
			if list && round == 1 {
				return `{"sshsail_tool":"list_sessions"}`, nil
			}
			if strings.Contains(h[len(h)-1].Content, "private command") {
				t.Fatal("exposed a shell title")
			}
			return `{"sshsail_tool":"select_chat_session","session":"1"}`, nil
		}
		_, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "select"}}, aiPrefs{Permission: allowAll}, req, nil, a.runAssistantAction, &tokenUsage{})
		return err
	}
	if err := run(true); err != nil || a.aiTarget != x {
		t.Fatal(err)
	}
	a.aiTarget = nil
	if err := run(false); err == nil || a.aiTarget != nil {
		t.Fatal("reused session across turns")
	}
}

func TestAssistantChainedHostChanges(t *testing.T) {
	a := assistantLibraryWorkspace(t)
	steps := []string{
		`{"sshsail_tool":"get_host_options","host":"dev"}`,
		`{"sshsail_tool":"relocate_host_folder","folder":"Team","destination":"Eng","more":true}`,
		`{"sshsail_tool":"get_host_options","host":"dev"}`,
		`{"sshsail_tool":"rename_host","host":"dev","new_name":"stage","more":true}`,
		`{"sshsail_tool":"set_host_options","host":"stage","keepalive":"45","more":true}`,
		`{"sshsail_tool":"get_host_options","host":"stage"}`,
		"done",
	}
	i := 0
	request := func(_ context.Context, turns []chatTurn, _ *tokenUsage) (string, error) {
		msg := turns[len(turns)-1].Content
		if i >= len(steps) || strings.Contains(msg, "private-user") || strings.Contains(msg, "test.example") {
			t.Fatal("unexpected request or exposed login details")
		}
		if (i == 2 || i >= 4) && strings.Contains(msg, "get_host_options dev") {
			t.Fatal("stale host options after edit")
		}
		if i == 3 && !strings.Contains(msg, "Eng/Web") {
			t.Fatal("missing updated host folder")
		}
		if i == 6 && (!strings.Contains(msg, "get_host_options stage") || !strings.Contains(msg, `\"keepalive\":\"45\"`)) {
			t.Fatal("missing updated host options")
		}
		i++
		return steps[i-1], nil
	}
	_, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "organize hosts"}}, aiPrefs{Permission: allowAll}, request, nil, a.runAssistantAction, &tokenUsage{})
	if err != nil || i != len(steps) || a.cfg.hostIndex("dev") >= 0 || a.cfg.hostIndex("stage") < 0 {
		t.Fatal(i, err)
	}
}
