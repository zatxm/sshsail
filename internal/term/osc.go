package term

import (
	"bytes"
	"strconv"
	"strings"
)

func (t *Terminal) dispatchOSC(command int, body []byte) {
	switch command {
	case 0, 2:
		t.title = strings.Map(func(r rune) rune {
			if r < 32 || r == 127 {
				return -1
			}
			return r
		}, string(body[:min(len(body), maxTitle)]))
	case 7:
		if cwd, ok := parseCwd(string(body)); ok {
			t.reportCwd(cwd)
		}
	case 8:
		_, target, ok := bytes.Cut(body, []byte{';'})
		if ok {
			t.pen.hyperlink = t.internHyperlink(target)
		}
	case 9:
		t.osc9(body)
	case 10, 11:
		if t.haveDefaults && bytes.Equal(body, []byte{'?'}) {
			color := t.defFG
			if command == 11 {
				color = t.defBG
			}
			t.answerOSCColor(command, color)
		}
	case 52:
		t.osc52(body)
	case 99:
		t.osc99(body)
	case 133:
		t.promptMarker(string(body))
	case 777:
		t.osc777(body)
	}
}

func (t *Terminal) answerOSCColor(command int, color [3]byte) {
	const hex = "0123456789abcdef"
	response := strconv.AppendInt(append(t.scratch[:0], "\x1b]"...), int64(command), 10)
	response = append(response, ";rgb:"...)
	for i, c := range color {
		if i > 0 {
			response = append(response, '/')
		}
		hi, lo := hex[c>>4], hex[c&15]
		response = append(response, hi, lo, hi, lo)
	}
	t.send(append(response, 0x1b, '\\'))
}

func (t *Terminal) promptMarker(value string) {
	trusted := t.promptToken != ""
	if trusted {
		marker, token, found := strings.Cut(value, ";sshsail=")
		if !found || token != t.promptToken {
			return
		}
		value = marker
	}
	switch value {
	case "A":
		t.inputStartSet = false
		t.markPromptStart(trusted)
		if trusted {
			t.ReclaimApplicationModes()
		}
		if t.promptStartFn != nil {
			t.promptStartFn()
		}
	case "B":
		t.markInputStart(trusted)
		if t.promptReadyFn != nil {
			t.promptReadyFn()
		}
	case "C":
		t.promptEnded()
		if t.commandStartFn != nil {
			t.commandStartFn()
		}
	default:
		status, ok := strings.CutPrefix(value, "D;")
		if !ok {
			return
		}
		t.promptEnded()
		code, err := strconv.ParseUint(status, 10, 8)
		if err != nil || strconv.FormatUint(code, 10) != status {
			return
		}
		if trusted {
			t.ReclaimApplicationModes()
		}
		if t.commandFinishedFn != nil {
			t.commandFinishedFn(int(code))
		}
	}
}
func (t *Terminal) promptEnded() {
	t.inputStartSet, t.promptActive, t.promptStale = false, false, false
	t.dropPromptRows()
}
