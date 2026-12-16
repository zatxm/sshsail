package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestHostsHeaderMenuOpensKnownHosts(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	for _, tc := range []struct{ language, hosts, knownHosts string }{
		{"zh-CN", "主机", "已知主机"},
		{"zh-TW", "主機", "已知主機"},
		{"en", "Hosts", "Known hosts"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			a := &workspace{cfg: Settings{Language: tc.language}, hostPanelOpen: true}
			a.build()
			a.buildControlPanel()
			a.hostPanel.Width(minPanelWidth).Hidden(false)
			host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: 900, Scale: 1}}
			view := a.doc.Mount(host)
			defer view.Close()
			view.Event(fego.Event{Kind: fego.Paint})
			more, add := host.node(a.tr("主机更多操作")), host.node(a.tr("新增主机"))
			if more.ID == 0 || add.ID == 0 || more.Bounds.Min.Y != add.Bounds.Min.Y || add.Bounds.Max.X > more.Bounds.Min.X {
				t.Fatalf("expected add and more in the host header: %v, %v", add.Bounds, more.Bounds)
			}
			if host.node(tc.knownHosts).ID != 0 || slices.ContainsFunc(host.nodes, func(n fego.AccessNode) bool {
				return n.Parent == more.Parent && n.Label == a.tr("新建目录")
			}) {
				t.Fatal("secondary actions should only appear in the host menu")
			}
			labels := 0
			for _, node := range host.nodes {
				if node.Role == "group" && node.Label == tc.hosts {
					labels++
				}
			}
			if labels != 2 {
				t.Fatalf("expected the navigation and header both to read %q, found %d", tc.hosts, labels)
			}
			view.Event(fego.Event{Kind: fego.AccessAction, AccessID: more.ID, Action: "press"})
			view.Event(fego.Event{Kind: fego.Paint})
			button, paste := host.node(tc.knownHosts), host.node(a.tr("粘贴"))
			folder := slices.ContainsFunc(host.nodes, func(n fego.AccessNode) bool {
				return n.Parent == button.Parent && n.Label == a.tr("新建目录") && !n.Disabled
			})
			if button.ID == 0 || button.Disabled || !folder || paste.ID == 0 || !paste.Disabled {
				t.Fatal("expected known hosts, new folder and disabled paste in the host menu")
			}
			view.Event(fego.Event{Kind: fego.AccessAction, AccessID: button.ID, Action: "press"})
			view.Event(fego.Event{Kind: fego.Paint})
			heading := slices.ContainsFunc(host.nodes, func(node fego.AccessNode) bool {
				return node.Role == "text" && node.Label == tc.knownHosts
			})
			if a.page != "known-hosts" || !heading || a.keysExpanded {
				t.Fatal("the host menu did not open the known hosts page directly")
			}
			empty := host.node(a.tr("暂无记录"))
			box := knownHostsParent(t, host, empty)
			card := knownHostsParent(t, host, box)
			if offset := empty.Bounds.Min.X + empty.Bounds.Max.X - card.Bounds.Min.X - card.Bounds.Max.X; offset < -2 || offset > 2 || card.Bounds.Dy() > 110 {
				t.Fatalf("expected a compact table with a centered label: %v, %v", card.Bounds, empty.Bounds)
			}
		})
	}
}

func knownHostsParent(t *testing.T, host *historyTestHost, child fego.AccessNode) fego.AccessNode {
	t.Helper()
	for _, node := range host.nodes {
		if node.ID == child.Parent {
			return node
		}
	}
	t.Fatalf("missing parent of %q", child.Label)
	return fego.AccessNode{}
}

func TestKnownHostsPageFiltersAndDeletesSelectedRow(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	keep := knownhosts.Line([]string{"first.test:22"}, key) + " keep this\n"
	remove := knownhosts.Line([]string{"second.test:2202"}, key) + " remove this\n"
	file := sshTrustPath(runningDataDir)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(keep+remove), 0600); err != nil {
		t.Fatal(err)
	}
	a := &workspace{guard: &appGuard{}}
	a.build()
	a.securityPage()
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: 900, Scale: 1}}
	view := a.doc.Mount(host)
	defer view.Close()
	frame := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	act := func(label, role, verb, value string) {
		t.Helper()
		frame()
		for _, node := range host.nodes {
			if node.Label == label && (role == "" || role == node.Role) {
				view.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: verb, Text: value})
				return
			}
		}
		t.Fatalf("missing control %q", label)
	}
	act("已知主机", "group", "press", "")
	frame()
	if !host.node("重新信任").Disabled || !host.node("删除").Disabled || host.node("first.test").ID == 0 || host.node("[second.test]:2202").ID == 0 {
		t.Fatal("known host table did not display both entries with disabled bulk actions")
	}
	act("搜索主机、类型、指纹或注释", "", "setValue", "remove this")
	frame()
	if host.node("first.test").ID != 0 || host.node("[second.test]:2202").ID == 0 {
		t.Fatal("search by comment did not filter the trust entries")
	}
	entry := host.node("[second.test]:2202")
	before := entry.Bounds
	row := knownHostsParent(t, host, entry)
	list := knownHostsParent(t, host, row)
	for list.Role != "list" {
		list = knownHostsParent(t, host, list)
	}
	card := knownHostsParent(t, host, list)
	if list.Bounds.Dy() != row.Bounds.Dy() || !list.Bounds.In(card.Bounds.Inset(1)) || card.Bounds.Dy() > 100 {
		t.Fatalf("filtered table should enclose a single row: card %v, list %v", card.Bounds, list.Bounds)
	}
	act("选择第2行主机记录", "checkbox", "press", "")
	frame()
	if host.node("重新信任").Disabled || host.node("删除").Disabled {
		t.Fatal("actions stayed disabled after selecting a concrete host")
	}
	if after := host.node("[second.test]:2202").Bounds; after != before || host.node("已选1条记录").ID != 0 {
		t.Fatalf("selecting a row moved the table: %v -> %v", before, after)
	}
	act("删除", "button", "press", "")
	act("确定", "button", "press", "")
	frame()
	got, err := os.ReadFile(file)
	if err != nil || string(got) != keep || host.node("没有匹配的主机记录").ID == 0 {
		t.Fatalf("delete modified an unselected row or failed to refresh: %q, %v", got, err)
	}
}
