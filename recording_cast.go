package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
	"unicode/utf8"
)

const (
	recordingFileMaxBytes            = 64 << 20
	recordingFileMaxEvents           = 1 << 20
	recordingMaxDuration             = 365 * 24 * time.Hour
	castDefaultCols, castDefaultRows = 80, 24
	castMaxCols, castMaxRows         = 400, 200
)

type recordingFile struct {
	title      string
	started    time.Time
	cols, rows int
	truncated  bool
	events     []terminalRecordingEvent
}

func (f *recordingFile) duration() time.Duration {
	if n := len(f.events); n != 0 {
		return f.events[n-1].at
	}
	return 0
}

type castMetadata struct {
	Version   int                       `json:"version"`
	Title     string                    `json:"title,omitempty"`
	Timestamp int64                     `json:"timestamp,omitempty"`
	Width     int                       `json:"width,omitempty"`
	Height    int                       `json:"height,omitempty"`
	Env       json.RawMessage           `json:"env,omitempty"`
	Term      *struct{ Cols, Rows int } `json:"term,omitempty"`
	Truncated bool                      `json:"sshsail_truncated,omitempty"`
}

// Only the trailing UTF-8 sequence can be incomplete. Invalid sequences
// elsewhere are replaced by the JSON encoder in the usual way.
func completeCastPrefix(b []byte) int {
	for i := len(b) - 1; i >= max(0, len(b)-utf8.UTFMax+1); i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return i
			}
			break
		}
	}
	return len(b)
}

func encodeAsciicast(r *terminalRecording, title string) []byte {
	meta := castMetadata{Version: 2, Width: r.cols, Height: r.rows, Title: title, Truncated: r.truncated, Env: json.RawMessage(`{"TERM":"xterm-256color"}`)}
	if meta.Width <= 0 || meta.Height <= 0 {
		meta.Width, meta.Height = castDefaultCols, castDefaultRows
	}
	if !r.wall.IsZero() {
		meta.Timestamp = r.wall.Unix()
	}
	var out bytes.Buffer
	out.Grow(r.bytes + 24*len(r.events))
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	// The values below consist entirely of JSON scalars and the writer is an in-memory buffer.
	_ = enc.Encode(meta)
	write := func(at float64, kind terminalRecordingDirection, data []byte) {
		code := "o"
		if kind == terminalRecordingInput {
			code = "i"
		}
		_ = enc.Encode([3]any{at, code, string(data)})
	}
	var tails [3][]byte
	var seconds float64
	for _, ev := range r.events {
		seconds = float64(ev.at.Microseconds()) / 1e6
		payload := ev.data
		if prefix := tails[ev.direction]; len(prefix) > 0 {
			payload = append(prefix, payload...)
		}
		end := completeCastPrefix(payload)
		if end > 0 {
			write(seconds, ev.direction, payload[:end])
		}
		tails[ev.direction] = append(tails[ev.direction][:0], payload[end:]...)
	}
	for _, stream := range []terminalRecordingDirection{terminalRecordingInput, terminalRecordingOutput} {
		if len(tails[stream]) > 0 {
			write(seconds, stream, tails[stream])
		}
	}
	return out.Bytes()
}

func decodeRecordingFile(data []byte) (*recordingFile, error) {
	if len(data) > recordingFileMaxBytes {
		return nil, errors.New("recording is too large")
	}
	header, lines, _ := bytes.Cut(data, []byte("\n"))
	var meta castMetadata
	if err := json.Unmarshal(header, &meta); err != nil || (meta.Version != 2 && meta.Version != 3) {
		return nil, errors.New("not a terminal recording")
	}
	if meta.Term != nil {
		meta.Width, meta.Height = meta.Term.Cols, meta.Term.Rows
	}
	f := &recordingFile{title: meta.Title, cols: castDefaultCols, rows: castDefaultRows, truncated: meta.Truncated}
	if meta.Width > 0 {
		f.cols = min(meta.Width, castMaxCols)
	}
	if meta.Height > 0 {
		f.rows = min(meta.Height, castMaxRows)
	}
	if meta.Timestamp > 0 {
		f.started = time.Unix(meta.Timestamp, 0)
	}
	var clock time.Duration
	for line := range bytes.Lines(lines) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		// Decode just the three protocol fields even if a producer adds more.
		var fields [3]json.RawMessage
		var seconds float64
		var code string
		if json.Unmarshal(line, &fields) != nil || fields[2] == nil || json.Unmarshal(fields[0], &seconds) != nil || json.Unmarshal(fields[1], &code) != nil || seconds < 0 || seconds > recordingMaxDuration.Seconds() {
			return nil, fmt.Errorf("invalid recording event after %d events", len(f.events))
		}
		ts := time.Duration(math.Round(seconds*1e6)) * time.Microsecond
		if meta.Version == 3 {
			ts += clock
		}
		clock = max(clock, min(ts, recordingMaxDuration))
		var stream terminalRecordingDirection
		switch code {
		case "o":
			stream = terminalRecordingOutput
		case "i":
			stream = terminalRecordingInput
		default:
			continue
		}
		if len(f.events) >= recordingFileMaxEvents {
			return nil, errors.New("recording has too many events")
		}
		var content string
		if err := json.Unmarshal(fields[2], &content); err != nil {
			return nil, err
		}
		f.events = append(f.events, terminalRecordingEvent{at: clock, direction: stream, data: []byte(content)})
	}
	return f, nil
}
