package scpclient

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Item struct {
	Name       string
	Size       int64
	Mode       fs.FileMode
	ModTime    time.Time
	UID, GID   uint32
	LinkTarget string
}

// Ask GNU ls for an unambiguous timestamp. BSD and BusyBox installations
// may only support the traditional month/day format.
func (c *Client) listing(name, flags string, limit int) ([]byte, error) {
	cmd := "LC_ALL=C ls " + flags
	script, err := Command(cmd+" --time-style=+%s -- {} 2>/dev/null || "+cmd+" -- {}", name, name)
	if err != nil {
		return nil, err
	}
	return c.Run(script, limit)
}

func (c *Client) List(directory string) ([]Item, error) {
	out, err := c.listing(directory, "-lAn", 16<<20)
	if err != nil {
		return nil, err
	}
	return ParseListing(out, time.Now())
}

func (c *Client) Stat(name string, follow bool) (Item, error) {
	flags := "-lAdn"
	if follow {
		flags += "L"
	}
	out, err := c.listing(name, flags, 64<<10)
	if err != nil {
		return Item{}, err
	}
	for raw := range bytes.Lines(out) {
		if item, ok := listingRow(raw, time.Now()); ok {
			item.Name = path.Base(item.Name)
			return item, nil
		}
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return Item{}, fs.ErrNotExist
	}
	return Item{}, fmt.Errorf("scp stat %q: %w", name, ErrProtocol)
}

func ParseListing(out []byte, now time.Time) ([]Item, error) {
	var result []Item
	for raw := range bytes.Lines(out) {
		if item, ok := listingRow(raw, now); ok && checkName(item.Name) == nil {
			if len(result) >= 200000 {
				return nil, ErrTooLarge
			}
			result = append(result, item)
		}
	}
	return result, nil
}

var listingPattern = regexp.MustCompile("^([-dlcbps][r-][w-][xsS-][r-][w-][xsS-][r-][w-][xtT-])[.+@]?[ \t]+[0-9]+[ \t]+([0-9]+)[ \t]+([0-9]+)[ \t]+([0-9]+(?:,[ \t]*[0-9]+)?)[ \t]+(-?[0-9]+|[A-Z][a-z]{2}[ \t]+[0-9]{1,2}[ \t]+(?:[0-9]{2}:[0-9]{2}|[0-9]{4}))[ \t](.+)$")

var fileKinds = map[byte]fs.FileMode{'d': fs.ModeDir, 'l': fs.ModeSymlink, 'p': fs.ModeNamedPipe, 's': fs.ModeSocket, 'b': fs.ModeDevice, 'c': fs.ModeCharDevice | fs.ModeDevice}

func listingRow(raw []byte, now time.Time) (Item, bool) {
	fields := listingPattern.FindStringSubmatch(string(bytes.TrimRight(raw, "\r\n")))
	if fields == nil || strings.ContainsRune(fields[6], 0) {
		return Item{}, false
	}
	uid, uidErr := strconv.ParseUint(fields[2], 10, 32)
	gid, gidErr := strconv.ParseUint(fields[3], 10, 32)
	if uidErr != nil || gidErr != nil {
		return Item{}, false
	}
	item := Item{Name: fields[6], UID: uint32(uid), GID: uint32(gid), Mode: fileKinds[fields[1][0]]}
	if !strings.Contains(fields[4], ",") {
		n, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil {
			return Item{}, false
		}
		item.Size = n
	}
	for i, grant := range fields[1][1:] {
		switch grant {
		case '-', 'T', 'S':
		default:
			item.Mode |= 0400 >> i
		}
		switch grant {
		case 's', 'S':
			if i == 2 {
				item.Mode |= fs.ModeSetuid
			} else {
				item.Mode |= fs.ModeSetgid
			}
		case 't', 'T':
			item.Mode |= fs.ModeSticky
		}
	}
	if item.Mode&fs.ModeSymlink != 0 {
		item.Name, item.LinkTarget, _ = strings.Cut(item.Name, " -> ")
	}
	stamp := strings.Join(strings.Fields(fields[5]), " ")
	if seconds, err := strconv.ParseInt(stamp, 10, 64); err == nil {
		item.ModTime = time.Unix(seconds, 0)
	} else {
		layout := "Jan 2 2006"
		clock := strings.Contains(stamp, ":")
		if clock {
			layout = "Jan 2 15:04 2006"
			stamp += " " + strconv.Itoa(now.Year())
		}
		date, err := time.Parse(layout, stamp)
		if err != nil {
			return Item{}, false
		}
		if clock && date.After(now.Add(48*time.Hour)) {
			date = date.AddDate(-1, 0, 0)
		}
		item.ModTime = date
	}
	return item, true
}
