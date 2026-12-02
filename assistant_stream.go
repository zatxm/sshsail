package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

type tokenUsage struct{ Input, Output int }
type apiUsage struct {
	Prompt      int `json:"prompt_tokens"`
	Completion  int `json:"completion_tokens"`
	Input       int `json:"input_tokens"`
	Output      int `json:"output_tokens"`
	CachedWrite int `json:"cache_creation_input_tokens"`
	CachedRead  int `json:"cache_read_input_tokens"`
}

func (u *tokenUsage) add(v apiUsage) {
	if u != nil {
		u.Input = max(u.Input, v.Prompt, v.Input+v.CachedWrite+v.CachedRead)
		u.Output = max(u.Output, v.Output, v.Completion)
	}
}

// All three HTTP formats use SSE framing. Deliver text at most ten times a second.
func streamedAnswer(r io.Reader, update func(string), usage *tokenUsage) (string, error) {
	scanner := bufio.NewScanner(io.LimitReader(r, 16<<20))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var answer, event strings.Builder
	var last time.Time
	ended := false
	flush := func() error {
		s := event.String()
		event.Reset()
		if s == "" {
			return nil
		}
		if s == "[DONE]" {
			ended = true
			return nil
		}
		var chunk struct {
			Usage    apiUsage
			Message  struct{ Usage apiUsage }
			Response struct{ Usage apiUsage }
			Type     string
			Delta    json.RawMessage
			Error    json.RawMessage
			Choices  []struct {
				Delta  struct{ Content string }
				Finish *string `json:"finish_reason"`
			}
		}
		if e := json.Unmarshal([]byte(s), &chunk); e != nil {
			return e
		}
		usage.add(chunk.Usage)
		usage.add(chunk.Response.Usage)
		usage.add(chunk.Message.Usage)
		if chunk.Type == "error" || chunk.Type == "response.failed" || len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return errors.New("模型服务中断了回复")
		}
		if chunk.Type == "response.completed" || chunk.Type == "message_stop" {
			ended = true
		}
		if len(chunk.Choices) > 0 {
			answer.WriteString(chunk.Choices[0].Delta.Content)
			if chunk.Choices[0].Finish != nil {
				ended = true
			}
		} else {
			switch chunk.Type {
			case "content_block_delta":
				var d struct{ Text string }
				if e := json.Unmarshal(chunk.Delta, &d); e != nil {
					return e
				}
				answer.WriteString(d.Text)
			case "response.output_text.delta":
				var t string
				if e := json.Unmarshal(chunk.Delta, &t); e != nil {
					return e
				}
				answer.WriteString(t)
			}
		}
		if answer.Len() > 2<<20 {
			return errors.New("回复过长")
		}
		if answer.Len() > 0 && time.Since(last) >= 100*time.Millisecond {
			update(answer.String())
			last = time.Now()
		}
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if e := flush(); e != nil {
				return "", e
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			if event.Len() > 0 {
				event.WriteByte('\n')
			}
			event.WriteString(strings.TrimPrefix(v, " "))
			if event.Len() > 1<<20 {
				return "", errors.New("回复过长")
			}
		}
	}
	if e := scanner.Err(); e != nil {
		return answer.String(), e
	}
	if e := flush(); e != nil {
		return "", e
	}
	if !ended || answer.Len() == 0 {
		return "", errors.New("模型服务中断了回复")
	}
	return answer.String(), nil
}
