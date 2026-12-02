package term

import (
	"encoding/base64"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxNotifyTitle  = 200
	maxNotifyBody   = 1000
	maxKittyPending = 4
)

type Notification struct{ Title, Body string }
type kittyPending struct {
	id          string
	title, body []byte
}

func (t *Terminal) SetNotify(fn func(Notification)) { t.notifyFn = fn }
func (t *Terminal) SetBell(fn func())               { t.bellFn = fn }

func cleanNotifyText(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, strings.ToValidUTF8(value, ""))
	value = strings.TrimSpace(value)
	if len(value) <= limit {
		return value
	}
	for !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}
func (t *Terminal) notify(title, body string) {
	if t.notifyFn == nil {
		return
	}
	report := Notification{Title: cleanNotifyText(title, maxNotifyTitle), Body: cleanNotifyText(body, maxNotifyBody)}
	if report.Title != "" || report.Body != "" {
		t.notifyFn(report)
	}
}

func (t *Terminal) osc9(data []byte) {
	body := string(data)
	command, rest, hasArgument := strings.Cut(body, ";")
	if command == "9" && hasArgument {
		t.oscWindowsDirectory(rest)
		return
	}
	if command != "" && (hasArgument || len(command) == 1) && strings.IndexFunc(command, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		return
	}
	t.notify("", body)
}
func (t *Terminal) osc777(data []byte) {
	command, rest, ok := strings.Cut(string(data), ";")
	if !ok {
		return
	}
	if command != "notify" {
		t.shellMetadata(command, rest)
		return
	}
	title, body, _ := strings.Cut(rest, ";")
	t.notify(title, body)
}

func (t *Terminal) osc99(data []byte) {
	if t.notifyFn == nil {
		return
	}
	attributes, payload, ok := strings.Cut(string(data), ";")
	if !ok {
		return
	}
	id, part := "", "title"
	finished, decode := true, false
	for field := range strings.SplitSeq(attributes, ":") {
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "i":
			id = value
		case "p":
			part = value
		case "d":
			finished = value != "0"
		case "e":
			decode = value == "1"
		}
	}
	if part != "title" && part != "body" {
		return
	}
	if decode {
		b, err := base64.StdEncoding.DecodeString(payload)
		if err != nil || !utf8.Valid(b) {
			return
		}
		payload = string(b)
	}
	i := 0
	for i < len(t.kittyNotes) && t.kittyNotes[i].id != id {
		i++
	}
	if i == len(t.kittyNotes) {
		if finished {
			t.notify(payload, "")
			return
		}
		if i == maxKittyPending {
			copy(t.kittyNotes, t.kittyNotes[1:])
			i--
			t.kittyNotes = t.kittyNotes[:i]
		}
		t.kittyNotes = append(t.kittyNotes, kittyPending{id: id})
	}
	entry := &t.kittyNotes[i]
	if part == "title" {
		entry.title = append(entry.title, payload[:min(len(payload), 2*maxNotifyTitle-len(entry.title))]...)
	} else {
		entry.body = append(entry.body, payload[:min(len(payload), 2*maxNotifyBody-len(entry.body))]...)
	}
	if finished {
		title, body := string(entry.title), string(entry.body)
		copy(t.kittyNotes[i:], t.kittyNotes[i+1:])
		t.kittyNotes[len(t.kittyNotes)-1] = kittyPending{}
		t.kittyNotes = t.kittyNotes[:len(t.kittyNotes)-1]
		if title == "" {
			title, body = body, ""
		}
		t.notify(title, body)
	}
}
