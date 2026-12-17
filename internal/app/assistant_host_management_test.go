package app

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func hostManagerFixture(t *testing.T) (*workspace, func(string)) {
	t.Helper()
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	a, press := assistantScriptFixture(t)
	a.cfg.HostGroups = []string{"Dev", "Dev/Extra", "Ops"}
	a.cfg.Hosts = nil
	for i, name := range []string{"Web-1", "web-2", "web-sftp", "db", "web-sub", "web-root"} {
		p := Profile{Name: name, Address: "private.example", User: "private-user", Port: 22, Group: "Dev", Protocol: "SSH"}
		switch i {
		case 2:
			p.Protocol = "SFTP"
		case 4:
			p.Group = "Dev/Extra"
		case 5:
			p.Group = ""
		}
		a.cfg.Hosts = append(a.cfg.Hosts, p)
	}
	if err := saveSettings(a.cfg); err != nil {
		t.Fatal(err)
	}
	return a, press
}

func TestAssistantHostQuery(t *testing.T) {
	a, _ := hostManagerFixture(t)
	for _, tc := range []struct{ params, want string }{
		{`"folder":"Dev","protocol":"SSH","filter":"WeB"`, `[{"Name":"Web-1","Protocol":"SSH","Folder":"Dev"},{"Name":"web-2","Protocol":"SSH","Folder":"Dev"}]`},
		{`"folder":"/"`, `[{"Name":"web-root","Protocol":"SSH","Folder":"/"}]`},
		{`"protocol":"SFTP"`, `[{"Name":"web-sftp","Protocol":"SFTP","Folder":"Dev"}]`},
		{`"filter":"private"`, "[]"},
	} {
		c, err := parseAssistantCall(`{"sshsail_tool":"list_hosts",` + tc.params + "}")
		if err != nil {
			t.Fatal(err)
		}
		got, err := a.runAssistantAction(c)
		if err != nil || got != tc.want {
			t.Fatal(got, err)
		}
	}
	for _, raw := range []string{
		`{"sshsail_tool":"list_hosts","protocol":"other"}`,
		`{"sshsail_tool":"list_hosts","folder":"missing"}`,
		`{"sshsail_tool":"move_hosts_to_folder","destination":"Ops"}`,
		`{"sshsail_tool":"move_hosts_to_folder","folder":"Dev","destination":"Dev"}`,
		`{"sshsail_tool":"move_hosts_to_folder","folder":"Dev","destination":"missing"}`,
		`{"sshsail_tool":"move_hosts_to_folder","folder":"Dev","destination":"Ops","more":true}`,
		`{"sshsail_tool":"move_hosts_to_folder","folder":"Dev","destination":"Ops","filter":"absent"}`,
		`{"sshsail_tool":"move_hosts_to_folder","folder":"Dev","destination":"Ops","recursive":"true"}`,
	} {
		c, err := parseAssistantCall(raw)
		if err == nil {
			if _, err = a.runAssistantAction(c); err == nil || a.currentDialog() != nil {
				t.Fatal("accepted", raw)
			}
		}
	}
}

func TestAssistantHostMoveBatch(t *testing.T) {
	for _, step := range []string{"confirm", "dismiss", "switch", "cancel", "added", "changed", "destination"} {
		t.Run(step, func(t *testing.T) {
			a, press := hostManagerFixture(t)
			c, err := parseAssistantCall(`{"sshsail_tool":"move_hosts_to_folder","folder":"Dev","destination":"Ops","protocol":"SSH","filter":"web"}`)
			if err != nil || !c.needsConsent(autoReview) || !strings.Contains(c.title("en"), "SSH") {
				t.Fatal(err, c)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := a.startAssistantAction(ctx, c)
			checkAssistantReceipt(t, d, "", false)
			expected := slices.Clone(a.cfg.Hosts)
			switch step {
			case "switch":
				a.aiGeneration++
			case "cancel":
				cancel()
			case "added", "changed", "destination":
				s, err := updateSettings(func(s *Settings) error {
					switch step {
					case "added":
						extra := s.Hosts[0]
						extra.Name = "web-3"
						s.Hosts = append(s.Hosts, extra)
					case "changed":
						s.Hosts[1].Port = 2222
					case "destination":
						s.HostGroups = slices.Delete(s.HostGroups, 2, 3)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				expected = s.Hosts
			}
			if step == "dismiss" {
				press("取消")
			} else {
				press("移动")
			}
			switch step {
			case "confirm":
				checkAssistantReceipt(t, d, "已移动2台主机", false)
				expected[0].Group, expected[1].Group = "Ops", "Ops"
			case "switch", "cancel", "dismiss":
				checkAssistantReceipt(t, d, "未修改", true)
			default:
				checkAssistantReceipt(t, d, "操作失败", true)
			}
			s, err := loadSettings()
			if err != nil || !slices.Equal(s.Hosts, expected) {
				t.Fatal("unexpected batch write", err)
			}
		})
	}
}

func TestAssistantHostReview(t *testing.T) {
	for _, step := range []string{"cancel", "delete", "jump", "busy", "move", "folder", "changed"} {
		t.Run(step, func(t *testing.T) {
			a, press := hostManagerFixture(t)
			c := assistantCall{name: "delete_host", host: "Web-1"}
			if step == "folder" || step == "changed" {
				c = assistantCall{name: "delete_host_folder", folder: "Dev"}
			}
			if step == "move" {
				c.name = "move_host"
			}
			d := a.startAssistantAction(t.Context(), c)
			checkAssistantReceipt(t, d, "", false)
			expected := slices.Clone(a.cfg.Hosts)
			switch step {
			case "cancel", "move":
				press("取消")
				checkAssistantReceipt(t, d, "已取消", true)
			case "busy", "jump", "changed":
				if step == "busy" {
					a.active.profile = &a.cfg.Hosts[0]
				} else {
					if step == "jump" {
						expected[1].JumpHost = "Web-1"
					} else {
						expected[0].Group = "Ops"
					}
					s := a.cfg
					s.Hosts = expected
					if err := saveSettings(s); err != nil {
						t.Fatal(err)
					}
				}
				press("确定")
				checkAssistantReceipt(t, d, "操作失败", true)
			case "folder":
				press("确定")
				checkAssistantReceipt(t, d, "已删除主机目录", false)
				for i := range expected {
					expected[i].Group = ""
				}
			case "delete":
				press("确定")
				checkAssistantReceipt(t, d, "已删除主机", false)
				expected = expected[1:]
			}
			s, err := loadSettings()
			if err != nil || !slices.Equal(s.Hosts, expected) || s.hasHostGroup("Dev") != (step != "folder") {
				t.Fatal("unexpected host update", err)
			}
		})
	}
}

func TestAssistantHostMoveFromModel(t *testing.T) {
	a, press := hostManagerFixture(t)
	requests := 0
	model := func(_ context.Context, turns []chatTurn, _ *tokenUsage) (string, error) {
		requests++
		if requests == 1 {
			return `{"sshsail_tool":"list_hosts","folder":"Dev","protocol":"SSH"}`, nil
		}
		got := turns[len(turns)-1].Content
		if requests != 2 || strings.Contains(got, "private") || strings.Contains(got, "web-sub") || !strings.Contains(got, "web-2") {
			t.Fatal("unexpected model input", got)
		}
		return `{"sshsail_tool":"move_hosts_to_folder","folder":"Dev","destination":"/","protocol":"SSH"}`, nil
	}
	run := func(c assistantCall) (string, error) {
		d := a.startAssistantAction(t.Context(), c)
		if c.name == "move_hosts_to_folder" {
			checkAssistantReceipt(t, d, "", false)
			press("移动")
			checkAssistantReceipt(t, d, "已移动3台主机", false)
		}
		return d.outcome(t.Context())
	}
	got, err := runAppChat(t.Context(), []chatTurn{{Role: "user", Content: "把Dev目录里的SSH主机全部移到根目录"}}, aiPrefs{Permission: allowAll}, model, nil, run, &tokenUsage{})
	if err != nil || got != "已移动3台主机" || requests != 2 || a.cfg.Hosts[0].Group != "" || a.cfg.Hosts[4].Group != "Dev/Extra" {
		t.Fatal(got, err, requests)
	}
}

func TestAssistantHostManualActions(t *testing.T) {
	a, press := hostManagerFixture(t)
	a.deleteHostGroup("Dev/Extra", nil)
	press("确定")
	if a.cfg.Hosts[4].Group != "Dev" {
		t.Fatal("manual folder removal")
	}
	done := false
	a.confirmDeleteHost(a.cfg.Hosts[4], func() { done = true }, nil)
	press("确定")
	if !done || a.cfg.hostIndex("web-sub") >= 0 {
		t.Fatal("manual host deletion")
	}
}
