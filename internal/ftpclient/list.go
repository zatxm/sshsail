package ftpclient

import (
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type entry struct {
	name     string
	size     int64
	mode     os.FileMode
	modified time.Time
}

func (e entry) Name() string       { return e.name }
func (e entry) Size() int64        { return e.size }
func (e entry) Mode() os.FileMode  { return e.mode }
func (e entry) ModTime() time.Time { return e.modified }
func (e entry) IsDir() bool        { return e.mode.IsDir() }
func (e entry) Sys() any           { return nil }

var unixLine = regexp.MustCompile(`^([-dlcbps][^ ]{9})[+@.]?\s+\d+\s+\S+\s+\S+\s+(\d+)\s+([A-Za-z]{3})\s+(\d+)\s+([0-9:]+)\s(.*)$`)
var dosLine = regexp.MustCompile(`(?i)^(\d{2}-\d{2}-\d{2,4})\s+(\d{1,2}:\d{2}[AP]M)\s+(<DIR>|\d+)\s+(.*)$`)

func parseEntry(line string, machine bool) (os.FileInfo, error) {
	if line == "" {
		return nil, nil
	}
	var e entry
	if machine {
		facts, name, ok := strings.Cut(line, " ")
		if !ok {
			return nil, errors.New("invalid FTP directory facts")
		}
		e.name = name
		var kind string
		hasMode := false
		for fact := range strings.SplitSeq(facts, ";") {
			k, v, _ := strings.Cut(fact, "=")
			switch strings.ToLower(k) {
			case "type":
				kind = strings.ToLower(v)
			case "size":
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil || n < 0 {
					return nil, errors.New("invalid FTP file size")
				}
				e.size = n
			case "modify":
				e.modified, _ = time.Parse("20060102150405", v)
			case "unix.mode":
				n, err := strconv.ParseUint(v, 8, 32)
				if err == nil {
					hasMode = true
					e.mode = os.FileMode(n) & 0777
				}
			}
		}
		switch {
		case kind == "dir":
			e.mode |= os.ModeDir
		case kind == "file":
		case strings.Contains(kind, "slink") || strings.Contains(kind, "symlink"):
			e.mode |= os.ModeSymlink
		default:
			return nil, nil
		}
		if !hasMode {
			if e.IsDir() {
				e.mode |= 0755
			} else {
				e.mode |= 0644
			}
		}
	} else if m := unixLine.FindStringSubmatch(line); m != nil {
		e.name = m[6]
		e.size, _ = strconv.ParseInt(m[2], 10, 64)
		switch m[1][0] {
		case 'd':
			e.mode = os.ModeDir
		case 'l':
			e.mode = os.ModeSymlink
			e.name, _, _ = strings.Cut(e.name, " -> ")
		case '-':
		default:
			return nil, nil
		}
		for i, v := range []byte(m[1][1:]) {
			if v != '-' && v != 'S' && v != 'T' {
				e.mode |= 1 << (8 - i)
			}
		}
		now := time.Now()
		date := m[3] + " " + m[4] + " " + m[5]
		if strings.Contains(m[5], ":") {
			e.modified, _ = time.Parse("Jan 2 15:04 2006", date+" "+strconv.Itoa(now.Year()))
			if e.modified.After(now.Add(24 * time.Hour)) {
				e.modified = e.modified.AddDate(-1, 0, 0)
			}
		} else {
			e.modified, _ = time.Parse("Jan 2 2006", date)
		}
	} else if m := dosLine.FindStringSubmatch(line); m != nil {
		e.name = m[4]
		if strings.EqualFold(m[3], "<DIR>") {
			e.mode = os.ModeDir | 0755
		} else {
			e.mode = 0644
			e.size, _ = strconv.ParseInt(m[3], 10, 64)
		}
		layout := "01-02-06 3:04PM"
		if len(m[1]) == 10 {
			layout = "01-02-2006 3:04PM"
		}
		e.modified, _ = time.Parse(layout, strings.ToUpper(m[1]+" "+m[2]))
	} else if strings.HasPrefix(line, "total ") {
		return nil, nil
	} else {
		return nil, errors.New("unrecognized FTP directory listing")
	}
	if e.name == "" || e.name == "." || e.name == ".." || strings.ContainsAny(e.name, "/\r\n\x00") {
		return nil, nil
	}
	return e, nil
}
