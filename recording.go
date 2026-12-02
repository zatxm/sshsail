package main

import (
	"slices"
	"time"
)

type terminalRecordingDirection byte

const (
	terminalRecordingInput     terminalRecordingDirection = 1
	terminalRecordingOutput    terminalRecordingDirection = 2
	terminalRecordingMaxBytes                             = 8 << 20
	terminalRecordingMaxEvents                            = 65536
	terminalRecordingMaxChunk                             = 64 << 10
)

type terminalRecordingEvent struct {
	at        time.Duration
	direction terminalRecordingDirection
	data      []byte
}

type terminalRecording struct {
	active, truncated bool
	wall              time.Time
	cols, rows, bytes int
	events            []terminalRecordingEvent
}

func (r *terminalRecording) stop() { r.active = false }

func (r *terminalRecording) append(at time.Duration, stream terminalRecordingDirection, b []byte) {
	if !r.active || len(b) == 0 {
		return
	}
	used := int(min(int64(len(b)), int64(terminalRecordingMaxBytes-r.bytes), int64(terminalRecordingMaxEvents-len(r.events))*terminalRecordingMaxChunk))
	// Own the input once, even when a large PTY read spans several events.
	block := slices.Clone(b[:used])
	r.bytes += used
	for part := range slices.Chunk(block, terminalRecordingMaxChunk) {
		r.events = append(r.events, terminalRecordingEvent{at: max(0, at), direction: stream, data: part})
	}
	if r.bytes == terminalRecordingMaxBytes || len(r.events) == terminalRecordingMaxEvents {
		r.stop()
		r.truncated = true
	}
}
