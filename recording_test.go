package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRecordingFormats(t *testing.T) {
	// An empty recording with a valid header for the discontinued binary format.
	if _, err := decodeRecordingFile([]byte("GOPREC\r\n\x01\x00\x00\x00\x00\x00\x00\x00")); err == nil {
		t.Fatal("accepted an obsolete binary recording")
	}
	raw := encodeAsciicast(&terminalRecording{truncated: true}, "")
	f, err := decodeRecordingFile(raw)
	if err != nil || !f.truncated || !bytes.Contains(raw, []byte(`"sshsail_truncated":true`)) {
		t.Fatal("lost truncation flag in current recording", err)
	}
}

func TestRecordingUnicodeAcrossChunks(t *testing.T) {
	r := terminalRecording{active: true, wall: time.Unix(42, 0)}
	stream := []byte("界🌊é水")
	var input, output strings.Builder
	for i := range stream {
		r.append(time.Duration(i)*time.Millisecond, terminalRecordingOutput, stream[i:i+1])
		r.append(time.Duration(i)*time.Millisecond, terminalRecordingInput, stream[i:i+1])
	}
	r.append(time.Second, terminalRecordingOutput, []byte{0xe3})
	raw := encodeAsciicast(&r, "测试")
	head, _, _ := bytes.Cut(raw, []byte("\n"))
	var meta struct {
		Version, Width, Height, Timestamp int
		Title                             string
	}
	if err := json.Unmarshal(head, &meta); err != nil || meta.Version != 2 || meta.Timestamp != 42 || meta.Width != 80 || meta.Height != 24 || meta.Title != "测试" {
		t.Fatal("invalid cast metadata", err)
	}
	f, err := decodeRecordingFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range f.events {
		if event.direction == terminalRecordingInput {
			input.Write(event.data)
		} else {
			output.Write(event.data)
		}
	}
	if input.String() != string(stream) || output.String() != string(stream)+"�" || f.duration() != time.Second {
		t.Fatal("interleaved UTF-8 carry corrupted a stream")
	}
}

func TestSnippetPlaceholdersNextToDockerFormat(t *testing.T) {
	format := `{{range $i, $c := .Containers}}{{if $c.Name}}{{$c.Name}}{{else}}{{printf "%v" .}}{{end}}{{end}}`
	cmd := format + " {{端口}} {{dns.host:example.org}} {{端口:22}} {{blank:}} {{end}}"
	defs := parseSnippetVariables(cmd)
	if len(defs) != 4 || defs[0].Name != "端口" || defs[0].DefaultValue != "22" || !defs[2].HasDefault {
		t.Fatal(defs)
	}
	if _, ok := applySnippetVariables(cmd, nil); ok {
		t.Fatal("required variable was ignored")
	}
	result, ok := applySnippetVariables(cmd, map[string]string{"dns.host": "{{other}}", "end": "done"})
	if !ok || result != format+" 22 {{other}} 22  done" {
		t.Fatalf("unexpected substitution %q", result)
	}
}
