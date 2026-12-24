package app

import (
	"archive/zip"
	"bytes"
	"cmp"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

const xshellFolder = "Xshell 的 Sessions 文件夹"

var hostImportTypes = []string{"SshSail", "PuTTY", "Xshell", xshellFolder, "MobaXterm", "WindTerm", "Electerm", "Netcatty", "SecureCRT", "FinalShell", "Xterminal", "XPipe", "Tabby", "WinSCP", "Remote Desktop Manager", "UniTerm", "mRemoteNG", "Motty", "Remmina", "ServerBox"}

func hostFolderSource(kind string) bool {
	switch kind {
	case xshellFolder, "WindTerm", "PuTTY", "SecureCRT", "FinalShell", "Xterminal", "XPipe", "Remmina":
		return true
	}
	return false
}

type hostSourceInput struct {
	keys       hostExportKeys
	password   string
	skipUnlock bool
}

type sourceHost struct{ name, group, protocol, address, port, user, password string }
type sourceFolder struct{ name, parent string }
type hostReader struct {
	input                     hostSourceInput
	windRoot                  string
	kind                      string
	hosts                     []sourceHost
	serial                    []Profile
	groups                    map[string]sourceFolder
	members                   map[string]string
	stores                    map[string]hostObject
	entries                   map[string]hostObject
	remaining, files, skipped int
}

func (r *hostReader) serialPort(h sourceHost, baud, bits, stop, parity, flow string) {
	rate, _ := strconv.Atoi(cmp.Or(baud, "9600"))
	p := Profile{Name: cmp.Or(h.name, h.address), Group: groupPath(h.group), Protocol: "串口", Address: h.address,
		Baud: rate, DataBits: cmp.Or(bits, "8"), StopBits: cmp.Or(stop, "1"), Flow: cmp.Or(flow, "n")}
	switch strings.ToLower(parity) {
	case "", "none", "n", "0":
		p.Parity = "n"
	case "odd", "o", "1":
		p.Parity = "o"
	case "even", "e", "2":
		p.Parity = "e"
	}
	if p.validateStored() != nil {
		r.skipped++
		return
	}
	r.serial = append(r.serial, p)
}

func groupPath(g string) string {
	if len(g) > 2048 {
		return ""
	}
	parts := strings.FieldsFunc(g, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) > maxFolderLevels {
		parts = parts[len(parts)-maxFolderLevels:]
	}
	g = strings.Join(parts, "/")
	if len(g) > 1024 || !validNoteFolder(g) {
		return ""
	}
	return g
}

func (r *hostReader) folder(id string) string {
	var parts []string
	seen := map[string]bool{}
	for len(parts) < maxFolderLevels && id != "" && !seen[id] {
		seen[id] = true
		f, ok := r.groups[id]
		if !ok || f.name == "" || len(f.name) > 256 {
			break
		}
		parts = append(parts, f.name)
		id = f.parent
	}
	slices.Reverse(parts)
	return strings.Join(parts, "/")
}

// Never bind foreign file paths, commands or credential IDs to local profiles.
func (h sourceHost) profile() (Profile, bool) {
	proto := strings.ToLower(strings.TrimSpace(h.protocol))
	switch proto {
	case "", "ssh1", "ssh2", "ssh shell", "sshshell", "ssh-shell", "ssh2 shell", "secure shell":
		proto = "ssh"
	case "rdpsimple":
		proto = "rdp"
	case "scp":
		proto = "sftp"
	}
	address := strings.TrimSpace(h.address)
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil || u.Hostname() == "" {
			return Profile{}, false
		}
		proto = strings.ToLower(u.Scheme)
		address = u.Hostname()
		if h.port == "" {
			h.port = u.Port()
		}
		if h.user == "" {
			h.user = u.User.Username()
		}
	}
	p := Profile{Name: strings.TrimSpace(h.name), Group: groupPath(h.group), User: strings.TrimSpace(h.user)}
	for _, s := range protocols {
		if strings.EqualFold(s, proto) {
			p.Protocol = s
			break
		}
	}
	if p.Protocol == "" || address == "" || len(address) > 1024 || len(p.User) > 512 || len(p.Name) > 1024 {
		return Profile{}, false
	}
	if p.Protocol != "ADB" {
		if i := strings.LastIndexByte(address, '@'); i >= 0 {
			if p.User == "" {
				p.User = address[:i]
			}
			address = address[i+1:]
		}
		if host, port, err := net.SplitHostPort(address); err == nil {
			address = host
			if h.port == "" {
				h.port = port
			}
		}
		address = strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")
		p.Port = ports[p.Protocol]
		if h.port != "" {
			v, err := strconv.Atoi(h.port)
			if err != nil {
				return Profile{}, false
			}
			p.Port = v
		}
	}
	if sshAuthProtocol(p.Protocol) {
		p.Auth = "auto"
	}
	p.Address = address
	if p.Name == "" {
		p.Name = p.Address
	}
	return p, p.validateStored() == nil
}

func sourceText(b []byte) ([]byte, error) {
	switch {
	case bytes.HasPrefix(b, []byte{255, 254}), bytes.HasPrefix(b, []byte{254, 255}):
		return unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder().Bytes(b)
	case len(b) > 4 && b[1] == 0 && b[3] == 0:
		return unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder().Bytes(b)
	case !utf8.Valid(b):
		return simplifiedchinese.GB18030.NewDecoder().Bytes(b)
	}
	return bytes.TrimPrefix(b, []byte{239, 187, 191}), nil
}

func readHostSource(kind, file string, input hostSourceInput) (HostBundle, int, error) {
	var b HostBundle
	if !slices.Contains(hostImportTypes, kind) {
		return b, 0, errHostFile
	}
	r := hostReader{kind: kind, input: input, groups: map[string]sourceFolder{}, members: map[string]string{}, remaining: hostFileLimit}
	info, err := os.Stat(file)
	if err != nil {
		return b, 0, err
	}
	if kind == "WindTerm" && info.IsDir() {
		r.windRoot = file
		file, err = hostSourceFile(file, "terminal/user.sessions")
		if err != nil {
			return b, 0, err
		}
		info, err = os.Stat(file)
		if err != nil {
			return b, 0, err
		}
	}
	switch {
	case info.IsDir() && kind == "Xterminal":
		db, e := hostSourceFile(file, "local-store.db", "sqlite/local-store.db", "userData/sqlite/local-store.db")
		if e != nil {
			return b, 0, e
		}
		err = r.xterminalDB(db)
	case info.IsDir():
		if !hostFolderSource(kind) {
			return b, 0, errHostFile
		}
		err = r.directory(file)
	case !info.Mode().IsRegular(), kind == xshellFolder:
		return b, 0, errHostFile
	case kind == "Xterminal" && !strings.EqualFold(filepath.Ext(file), ".json"):
		err = r.xterminalDB(file)
	default:
		if info.Size() > hostFileLimit {
			return b, 0, errors.New("配置文件过大")
		}
		data, e := readNotebookFileLimit(file, hostFileLimit)
		if e != nil {
			return b, 0, e
		}
		defer clear(data)
		return r.readFile(filepath.Base(file), data)
	}
	return r.finish(err)
}

func (r *hostReader) readFile(file string, data []byte) (HostBundle, int, error) {
	var b HostBundle
	var err, e error
	kind, input := r.kind, r.input
	if kind == "SshSail" {
		keys := input.keys
		b, e = decodeHosts(data, keys)
		if errors.Is(e, errHostKeys) && keys == (hostExportKeys{}) {
			if cfg, err := loadSettings(); err == nil {
				if saved, err := cfg.exportKeys(); err == nil {
					b, e = decodeHosts(data, saved)
				}
			}
		}
		return b, 0, e
	}
	if kind == "Motty" {
		return readMottyCatalog(bytes.TrimPrefix(data, []byte{239, 187, 191}), input.password)
	}
	if kind == "ServerBox" && bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		gz, e := gzip.NewReader(bytes.NewReader(data))
		if e != nil {
			return b, 0, errHostFile
		}
		data, e = io.ReadAll(io.LimitReader(gz, hostFileLimit+1))
		gz.Close()
		if e != nil {
			return b, 0, errHostFile
		}
	}
	if kind == "Xshell" && bytes.HasPrefix(data, []byte("PK")) {
		err = r.xshellArchive(data)
	} else {
		err = r.parse(filepath.Base(file), data)
	}
	return r.finish(err)
}

func (r *hostReader) finish(err error) (HostBundle, int, error) {
	var b HostBundle
	if err != nil {
		return b, 0, err
	}
	if r.kind == "XPipe" {
		r.xpipeHosts()
	}
	return r.bundle(b)
}

func (r *hostReader) bundle(b HostBundle) (HostBundle, int, error) {
	if len(r.hosts)+len(r.serial) > hostCountLimit {
		return b, 0, errors.New("配置文件过大")
	}
	remaining := hostFileLimit
	for _, h := range r.hosts {
		if r.kind == "FinalShell" || r.kind == "Xterminal" || r.kind == "XPipe" {
			h.group = r.folder(h.group)
		}
		p, ok := h.profile()
		if !ok {
			r.skipped++
			continue
		}
		if !sharedAllowed(p.Protocol, p.authMethod()) {
			h.password = ""
		}
		remaining -= len(h.password)
		if remaining < 0 {
			return HostBundle{}, 0, errors.New("配置文件过大")
		}
		b.Hosts = append(b.Hosts, hostTransfer{Profile: p, Password: h.password})
	}
	for _, p := range r.serial {
		b.Hosts = append(b.Hosts, hostTransfer{Profile: p})
	}
	if len(b.Hosts) == 0 {
		return b, r.skipped, errNoHosts
	}
	return b, r.skipped, nil
}

func (b HostBundle) selectedLogins(kind string, save bool) HostBundle {
	if kind != "SshSail" && !save {
		b.Hosts = slices.Clone(b.Hosts)
		for i := range b.Hosts {
			b.Hosts[i].Password = ""
		}
	}
	return b
}

func hostSourceFile(root string, names ...string) (string, error) {
	for _, candidate := range names {
		name := filepath.Join(root, candidate)
		if info, err := os.Lstat(name); err == nil && info.Mode().IsRegular() {
			real, err := filepath.EvalSymlinks(name)
			base, e := filepath.EvalSymlinks(root)
			rel, re := filepath.Rel(base, real)
			if err == nil && e == nil && re == nil && filepath.IsLocal(rel) {
				return real, nil
			}
		}
	}
	return "", errHostFile
}

func (r *hostReader) directory(root string) error {
	sub := map[string]string{"FinalShell": "conn", "SecureCRT": "Sessions"}[r.kind]
	if sub != "" {
		if info, e := os.Lstat(filepath.Join(root, sub)); e == nil && info.IsDir() {
			root = filepath.Join(root, sub)
		}
	}
	return filepath.WalkDir(root, func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			if name != root && (strings.HasPrefix(d.Name(), ".") ||
				r.kind == "FinalShell" && slices.Contains([]string{"backup", "temp", "deleted"}, strings.ToLower(d.Name()))) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		base := strings.ToLower(d.Name())
		ext := filepath.Ext(base)
		switch r.kind {
		case xshellFolder:
			if ext != ".xsh" {
				return nil
			}
		case "SecureCRT":
			if ext != ".ini" || base == "default.ini" {
				return nil
			}
		case "FinalShell":
			if base != "folder.json" && !strings.HasSuffix(base, "_connect_config.json") {
				return nil
			}
		case "XPipe":
			if base != "category.json" && base != "store.json" && base != "entry.json" {
				return nil
			}
		case "Remmina":
			if ext != ".remmina" {
				return nil
			}
		}
		rel, e := filepath.Rel(root, name)
		if e != nil {
			return e
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		if info.Size() > int64(r.remaining) || r.files >= hostCountLimit {
			return errors.New("配置文件过大")
		}
		data, e := readNotebookFileLimit(name, r.remaining)
		if e != nil {
			return e
		}
		if e = r.parse(filepath.ToSlash(rel), data); errors.Is(e, errHostFile) {
			r.skipped++
			return nil
		}
		return e
	})
}

func (r *hostReader) xshellArchive(data []byte) error {
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return errHostFile
	}
	for _, f := range z.File {
		if !strings.EqualFold(path.Ext(f.Name), ".xsh") || !f.Mode().IsRegular() {
			continue
		}
		if f.UncompressedSize64 > uint64(r.remaining) {
			return errors.New("配置文件过大")
		}
		file, e := f.Open()
		if e != nil {
			return errHostFile
		}
		raw, e := io.ReadAll(io.LimitReader(file, int64(r.remaining)+1))
		file.Close()
		if e != nil {
			return errHostFile
		}
		name, err := sourceText([]byte(f.Name))
		if err != nil {
			return errHostFile
		}
		if e = r.parse(strings.TrimPrefix(strings.ReplaceAll(string(name), "\\", "/"), "Sessions/"), raw); e != nil {
			return e
		}
	}
	return nil
}

func (r *hostReader) parse(file string, data []byte) error {
	r.remaining -= len(data)
	r.files++
	if r.files > hostCountLimit || r.remaining < 0 || len(r.hosts)+len(r.serial) > hostCountLimit {
		return errors.New("配置文件过大")
	}
	b, e := sourceText(data)
	if e != nil {
		return errHostFile
	}
	switch r.kind {
	case "PuTTY", "Xshell", xshellFolder, "MobaXterm", "SecureCRT", "WinSCP", "Remmina":
		return r.ini(file, string(b))
	case "Netcatty":
		return r.csv(b)
	case "mRemoteNG":
		return r.xml(b)
	case "Remote Desktop Manager":
		switch {
		case bytes.HasPrefix(bytes.TrimSpace(b), []byte("<")):
			return r.xml(b)
		case strings.EqualFold(path.Ext(file), ".csv"):
			return r.csv(b)
		}
	}
	return r.structured(file, b)
}
