package app

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/unicode"
)

func sourceFixture(t *testing.T, dir, file string, data []byte) string {
	t.Helper()
	full := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0600); err != nil {
		t.Fatal(err)
	}
	return full
}
func TestHostSources(t *testing.T) {
	examples := map[string]map[string]string{
		"PuTTY":      {"ssh.reg": "Windows Registry Editor Version 5.00\n[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\Lab%2FNode]\n\"HostName\"=\"node.example\"\n\"UserName\"=\"bob\"\n\"PortNumber\"=dword:000008ae\n\"Protocol\"=\"ssh\""},
		"Xshell":     {"connections.xts": "[CONNECTION]\nHost=node.example\nPort=2222\nProtocol=SSH\n[CONNECTION:AUTHENTICATION]\nUserName=bob"},
		xshellFolder: {"Lab/Node.xsh": "[CONNECTION]\nHost=node.example\nPort=2222\n[CONNECTION:AUTHENTICATION]\nUserName=bob"},
		"MobaXterm":  {"file.mxtsessions": "[Bookmarks_1]\nSubRep=Lab\nNode=#109#0%node.example%2222%bob%%-1"},
		"WindTerm":   {"user.sessions": `[{"session.label":"Node","session.target":"bob@node.example","session.group":"Lab","session.protocol":"SSH","session.port":2222}]`},
		"Electerm":   {"bookmarks.json": `{"bookmarkGroups":[{"id":"g","title":"Lab","bookmarkIds":["x"]}],"bookmarks":[{"id":"x","title":"Node","host":"node.example","port":"2222","username":"bob","password":"never"}]}`},
		"Netcatty":   {"hosts.csv": "Groups,Label,Hostname/IP,Protocol,Port,Username,Password\r\nLab,Node,node.example,ssh,2222,bob,never\r\n"},
		"SecureCRT": {"Sessions/Lab/Node.ini": `S:"Protocol Name"=SSH2
S:"Hostname"=node.example
D:"[SSH2] Port"=000008ae
S:"Username"="bob"`},
		"FinalShell":             {"conn/g/folder.json": `{"id":"g","name":"Lab","parent_id":"root"}`, "conn/g/n_connect_config.json": `{"name":"Node","parent_id":"g","host":"node.example","port":2222,"user_name":"bob","conection_type":100}`},
		"Xterminal":              {"db.json": `{"groups":[{"id":"g","name":"Lab"}],"servers":[{"title":"Node","host":"node.example","port":2222,"username":"bob","groupId":"g"}]}`},
		"XPipe":                  {"storage/categories/l/category.json": `{"uuid":"lab","name":"Lab"}`, "storage/stores/n/entry.json": `{"uuid":"n","name":"Node","categoryUuid":"lab"}`, "storage/stores/n/store.json": `{"type":"ssh","host":"node.example","port":2222,"identity":{"ref":"user"}}`, "storage/stores/i/entry.json": `{"uuid":"user"}`, "storage/stores/i/store.json": `{"type":"syncedIdentity","username":"bob"}`},
		"Tabby":                  {"config.yaml": "groups: [{id: grp, name: Lab}]\nprofiles:\n  - type: ssh\n    name: Node\n    group: grp\n    options: {host: node.example, user: bob, port: 2222}"},
		"WinSCP":                 {"WinSCP.ini": "[Sessions\\Lab/Node]\nHostName=node.example\nUserName=bob\nPortNumber=2222\nFSProtocol=2"},
		"Remote Desktop Manager": {"export.rdm": `{"Connections":[{"Name":"Node","Group":"Lab","ConnectionType":77,"Terminal":{"Host":"node.example","HostPort":2222,"Username":"bob"}}]}`},
		"UniTerm":                {"export.json": `{"format":"uniterm","groups":[{"id":"g","name":"Lab"}],"connections":[{"type":"ssh","name":"Node","host":"node.example","port":2222,"user":"bob","groupId":"g"}]}`},
		"mRemoteNG":              {"confCons.xml": `<Connections><Node Name="Lab" Type="Container"><Node Type="Connection" Name="Node" Protocol="SSH2" Hostname="node.example" Username="bob" Port="2222" /></Node></Connections>`},
		"Motty":                  {"motty-hosts.json": `{"format":"motty-host-catalog","version":4,"hosts":[{"label":"Node","address":"node.example","port":2222,"user":"bob","group":"Lab"}]}`},
		"Remmina":                {"node.remmina": "[remmina]\nname=Node\ngroup=Lab\nprotocol=SSH\nserver=node.example:2222\nusername=bob\npassword=never"},
		"ServerBox":              {"backup.json": `{"spis":{"one":{"name":"Node","group":"Lab","routes":[{"nodeId":"n"}]}},"nodes":{"n":{"kind":"ssh","host":"node.example","port":2222,"credentialId":"u"}},"credentials":{"u":{"user":"bob"}}}`},
	}
	if len(examples) != len(hostImportTypes)-1 {
		t.Fatal("missing fixture")
	}
	for _, kind := range hostImportTypes[1:] {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			var input string
			for name, text := range examples[kind] {
				data := []byte(text)
				switch kind {
				case "PuTTY":
					var e error
					data, e = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes(data)
					if e != nil {
						t.Fatal(e)
					}
				case "Xshell":
					var buf bytes.Buffer
					w := zip.NewWriter(&buf)
					entry, e := w.Create("Sessions/Lab/Node.xsh")
					if e != nil {
						t.Fatal(e)
					}
					if _, e = entry.Write(data); e != nil {
						t.Fatal(e)
					}
					if e = w.Close(); e != nil {
						t.Fatal(e)
					}
					data = buf.Bytes()
				}
				input = sourceFixture(t, root, name, data)
			}
			if kind == xshellFolder || kind == "SecureCRT" || len(examples[kind]) > 1 {
				input = root
			}
			b, skip, e := readHostSource(kind, input, hostSourceInput{})
			if e != nil || len(b.Hosts) != 1 || skip != 0 {
				t.Fatal(e, len(b.Hosts), skip)
			}
			p := b.selectedLogins(kind, false).Hosts[0]
			protocol := "SSH"
			if kind == "WinSCP" {
				protocol = "SFTP"
			}
			if p.Name != "Node" || p.Group != "Lab" || p.User != "bob" || p.Protocol != protocol || p.Address != "node.example" || p.Port != 2222 || p.Password != "" || p.Secret != "" || p.Key != "" || p.LoginCommand != "" {
				t.Fatalf("wrong profile: %+v", p)
			}
		})
	}
}
func TestHostSourcesXterminalDB(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("Python SQLite fixture unavailable")
	}
	root := t.TempDir()
	db := filepath.Join(root, "userData", "sqlite", "local-store.db")
	if err := os.MkdirAll(filepath.Dir(db), 0700); err != nil {
		t.Fatal(err)
	}
	code := `import sys,sqlite3
db=sqlite3.connect(sys.argv[1])
db.execute('create table local_store(store_key text,payload text)')
db.executemany('insert into local_store values (?,?)',[
('a-GeneralDatabaseLocalImp-SERVER','{"_id":"g","name":"Team"}'),
('b-GeneralDatabaseLocalImp-SERVER','{"_id":"g","name":"Other"}'),
('a-GeneralDatabaseLocalImp-ServerDatabaseLocalImp','{"title":"web","host":"example.org","groupId":"g","port":22}')])
db.commit()
db.close()`
	if out, e := exec.Command(python, "-c", code, db).CombinedOutput(); e != nil {
		t.Fatal(string(out), e)
	}
	for _, path := range []string{db, root, filepath.Dir(filepath.Dir(db))} {
		b, _, e := readHostSource("Xterminal", path, hostSourceInput{})
		if e != nil || len(b.Hosts) != 1 || b.Hosts[0].Group != "Team" {
			t.Fatal(e, b.Hosts)
		}
	}
}

func TestHostSourcesInvalid(t *testing.T) {
	for _, v := range []string{"", "local address", "not\nvalid", "host:65536", "/dev/null", "ssh://a:bad/", "-bad", "ssh://u:pass@host:99999"} {
		if _, ok := (sourceHost{address: v}).profile(); ok {
			t.Fatal(v)
		}
	}
	s := `{"bookmarks":[{"host":"valid","type":"rdp"},{"host":"invalid","type":"local"}]}`
	b, n, e := readHostSource("Electerm", sourceFixture(t, t.TempDir(), "data.json", []byte(s)), hostSourceInput{})
	if e != nil || n != 1 || len(b.Hosts) != 1 || b.Hosts[0].Port != 3389 {
		t.Fatal(e, n)
	}
	if _, _, e = readHostSource("SshSail", sourceFixture(t, t.TempDir(), "not.json", []byte(strings.Repeat("a", 20))), hostSourceInput{}); e == nil {
		t.Fatal("invalid file")
	}
}

func TestHostSourcesServerBoxLegacy(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err := gz.Write([]byte(`{"spis":[{"name":"legacy","ip":"host","port":2222,"user":"admin"},{"name":"nested","ssh":{"ip":"node","user":"other"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = gz.Close(); err != nil {
		t.Fatal(err)
	}
	b, n, err := readHostSource("ServerBox", sourceFixture(t, t.TempDir(), "hosts.gz", buf.Bytes()), hostSourceInput{})
	if err != nil || n != 0 || len(b.Hosts) != 2 || b.Hosts[0].Port != 2222 || b.Hosts[1].Address != "node" || b.Hosts[1].User != "other" {
		t.Fatal(err, n, b.Hosts)
	}
}

func TestHostSourcesSerial(t *testing.T) {
	for kind, doc := range map[string]string{
		"PuTTY":   "Protocol=serial\nSerialLine=COM6\nSerialSpeed=dword:0001c200\nSerialDataBits=7\nSerialStopHalfbits=4\nSerialParity=2\n",
		"UniTerm": `{"format":"uniterm","connections":[{"type":"serial","serialPort":"COM6","serialBaudRate":115200,"serialParity":"even","serialDataBits":7,"serialStopBits":2}]}`,
	} {
		b, n, e := readHostSource(kind, sourceFixture(t, t.TempDir(), "serial", []byte(doc)), hostSourceInput{})
		if e != nil || n != 0 || len(b.Hosts) != 1 {
			t.Fatal(kind, e, n)
		}
		p := b.Hosts[0]
		if p.Protocol != "串口" || p.Address != "COM6" || p.Baud != 115200 || p.Parity != "e" || p.DataBits != "7" || p.StopBits != "2" {
			t.Fatal(kind, p)
		}
	}
}

// Test data contains only synthetic hosts. Motty's SealEnvelope wrote the catalog;
// independent Python cryptography fixtures cover the other two formats.
func TestHostSourcesProtected(t *testing.T) {
	for _, tc := range []struct {
		kind, file string
		prompt     error
	}{
		{"Motty", "motty-hosts-encrypted.json", errSourcePassword},
		{"Tabby", "tabby.yaml", errSourcePassword},
		{"UniTerm", "export.utm", errOptionalPassword},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			hostTransferHome(t)
			file := filepath.Join("testdata", "hosts", tc.file)
			read := func(input hostSourceInput) (HostBundle, int, error) { return readHostSource(tc.kind, file, input) }
			if b, _, err := read(hostSourceInput{}); err != tc.prompt || len(b.Hosts) > 0 {
				t.Fatal("prompt", err)
			}
			if b, _, err := read(hostSourceInput{password: "wrong"}); err != errSourceUnlock || len(b.Hosts) > 0 {
				t.Fatal("wrong password", err)
			}
			if tc.prompt == errOptionalPassword {
				b, _, err := read(hostSourceInput{skipUnlock: true})
				if err != nil || len(b.Hosts) != 1 || b.Hosts[0].Password != "" {
					t.Fatal("skip", err)
				}
			} else if _, _, err := read(hostSourceInput{skipUnlock: true}); err != errSourcePassword {
				t.Fatal("unlock required", err)
			}
			b, n, err := read(hostSourceInput{password: "test only 42!"})
			if err != nil || len(b.Hosts) == 0 || b.Hosts[0].Address != "node.test" {
				t.Fatal("retry", err)
			}
			only := b.selectedLogins(tc.kind, false)
			for _, h := range only.Hosts {
				if h.Password != "" || h.Secret != "" || h.OTP != "" {
					t.Fatal("opt-out ignored")
				}
			}
			if tc.kind != "Motty" {
				if n != 0 || len(b.Hosts) != 1 || b.Hosts[0].Password != "login" {
					t.Fatal("missing login")
				}
				s, count, err := only.importInto("")
				if err != nil || count != 1 || s.Hosts[0].Secret != "" {
					t.Fatal("unexpected login stored", err)
				}
				return
			}
			if len(b.Hosts) != 3 || n != 1 || b.Hosts[0].Group != "Lab/OSS" || b.Hosts[1].User != "runner" || b.Hosts[1].Protocol != "Mosh" || b.Hosts[2].Password != "" {
				t.Fatal("unexpected catalog mapping")
			}
			s, count, err := b.selectedLogins(tc.kind, true).importInto("")
			if err != nil || count != 3 || !s.hasHostGroup("Empty") {
				t.Fatal("cannot import", count, err)
			}
			for i, want := range []string{" sample pass ", "login2"} {
				if pass, e := credentials.Get("password-" + s.Hosts[i].Secret); e != nil || pass != want {
					t.Fatal("saved login", i, e)
				}
			}
			b.Hosts[0].Password = "replacement"
			s, count, err = b.importInto("")
			if err != nil || count != 0 {
				t.Fatal("duplicates", err)
			}
			if pass, e := credentials.Get("password-" + s.Hosts[0].Secret); e != nil || pass != " sample pass " {
				t.Fatal("existing password changed")
			}
		})
	}
}

func TestHostSourcesMottyValidation(t *testing.T) {
	data, err := os.ReadFile("testdata/hosts/motty-hosts-encrypted.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{`"memory_kib":65536`, `"memory_kib":4294967295`}, {`"version":1`, `"version":2`}, {`"threads":4`, `"threads":0`}, {"argon2id", "unknown"}} {
		v := bytes.Replace(data, []byte(pair[0]), []byte(pair[1]), 1)
		if _, _, e := readMottyCatalog(v, ""); e != errHostFile {
			t.Fatal("accepted invalid envelope", pair, e)
		}
	}
	pos := bytes.Index(data, []byte(`"data":"`)) + len(`"data":"`)
	if data[pos] == 'A' {
		data[pos] = 'B'
	} else {
		data[pos] = 'A'
	}
	if _, _, e := readMottyCatalog(data, "test only 42!"); e != errSourceUnlock {
		t.Fatal("altered payload", e)
	}
	raw := []byte(`{"format":"motty-host-catalog","version":4,"hosts":[{"id":"h","address":"example.test"}],"secrets":[{"name":"host:h:password","value":"untrusted"}]}`)
	b, _, err := readMottyCatalog(raw, "")
	if err != nil || len(b.Hosts) != 1 || b.Hosts[0].Password != "" {
		t.Fatal("unexpected plain catalog login", err)
	}
}

func TestHostSourcesLoginSelection(t *testing.T) {
	for kind, doc := range map[string]string{
		"WindTerm": `[{"session.target":"one","session.autoLogin":{"session.user":"a","Password":"test"}},{"session.target":"two","session.autoLogin":{"PasswordEnabled":false,"Password":"ignore"}}]`,
		"Electerm": `{"bookmarks":[{"host":"one","password":"test"},{"host":"two","authType":"privateKey","password":"ignore"}]}`,
		"Netcatty": "Hostname/IP,Password,KeyPath\none,test,\ntwo,ignore,/a/key\n",
		"Tabby":    "profiles:\n  - type: ssh\n    options: {host: one, password: test}\n  - type: ssh\n    options: {host: two, auth: key, password: ignore}\n",
	} {
		b, _, err := readHostSource(kind, sourceFixture(t, t.TempDir(), "input", []byte(doc)), hostSourceInput{})
		if err != nil || len(b.Hosts) != 2 || b.Hosts[0].Password != "test" || b.Hosts[1].Password != "" || b.selectedLogins(kind, false).Hosts[0].Password != "" {
			t.Fatal(kind, err)
		}
	}
}

func TestHostSourcesWindTermFolder(t *testing.T) {
	dir := t.TempDir()
	sourceFixture(t, dir, "user.config", []byte(`{"application.fingerprint":"fixture-salt","application.masterPassword":true}`))
	sourceFixture(t, dir, "terminal/onekeys.config", []byte(`[{"uuid":"acct","type":"SshOneKey","auth":"Q0ZcTsVl0/7w/Ym0dVXWMrQ/Br1qanw9+w5dVwNoIWF55xuVSw5xhGqwORXXhirl4sHGXV/ZcU9Vw6kHWxZho75txu9Y2iR+3gUufzLElwU="}]`))
	file := sourceFixture(t, dir, "terminal/user.sessions", []byte(`[{"session.target":"node.test","session.oneKey":"acct"}]`))
	for _, path := range []string{file, dir} {
		b, _, err := readHostSource("WindTerm", path, hostSourceInput{skipUnlock: path == dir})
		if err != nil || len(b.Hosts) != 1 || b.Hosts[0].Password != "" {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		password string
		want     error
	}{{"", errOptionalPassword}, {"fail", errSourceUnlock}, {"test only 42!", nil}} {
		b, _, err := readHostSource("WindTerm", dir, hostSourceInput{password: tc.password})
		if err != tc.want {
			t.Fatal("unlock", err)
		}
		if err == nil && (len(b.Hosts) != 1 || b.Hosts[0].User != "runner" || b.Hosts[0].Password != "example") {
			t.Fatal("wrong account")
		}
	}
}

func TestHostSourcesTabbyVaultOptional(t *testing.T) {
	data, err := os.ReadFile("testdata/hosts/tabby.yaml")
	if err != nil {
		t.Fatal(err)
	}
	path := sourceFixture(t, t.TempDir(), "config.yaml", bytes.Replace(data, []byte("encrypted: true"), []byte(`groups:
  - { id: root, name: Lab }
  - { id: child, name: QA, parentGroupId: root }
profiles:
  - { name: Node, type: ssh, group: child, options: { host: node.test, user: run } }
  - { name: Other, type: ssh, options: { host: node.test, user: other } }
  - { name: Via, type: ssh, options: { host: node.test, user: run, jumpHost: proxy } }`), 1))
	if _, _, e := readHostSource("Tabby", path, hostSourceInput{}); e != errOptionalPassword {
		t.Fatal(e)
	}
	for _, in := range []hostSourceInput{{skipUnlock: true}, {password: "test only 42!"}} {
		b, skip, e := readHostSource("Tabby", path, in)
		if e != nil || len(b.Hosts) != 2 || skip != 1 || b.Hosts[0].Group != "Lab/QA" || (b.Hosts[0].Password == "login") == in.skipUnlock || b.Hosts[1].Password != "" {
			t.Fatal("vault matching", e)
		}
	}
}
