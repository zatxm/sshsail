package app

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

var (
	errStreamInterrupted = errors.New("模型服务中断了回复")
	errOutputLimit       = errors.New("回复已达到模型输出上限")
	errFiltered          = errors.New("模型服务已过滤本次回复")
)

type incompleteDetails struct {
	Reason string `json:"reason"`
}

// Interpret the provider's final status before accepting a reply or dispatching tools.
// Only fixed, local messages may reach the UI or logs.
func modelFinishError(status, reason string) error {
	switch reason {
	case "length", "max_tokens", "max_output_tokens", "model_context_window_exceeded":
		return errOutputLimit
	case "content_filter", "refusal":
		return errFiltered
	case "error", "failed":
		return errStreamInterrupted
	}
	switch status {
	case "incomplete", "in_progress", "queued", "failed", "cancelled", "canceled", "response.incomplete", "response.failed", "response.cancelled", "error":
		return errStreamInterrupted
	}
	return nil
}

// All three HTTP formats use SSE framing. Deliver text at most ten times a second.
func streamedAnswer(r io.Reader, update func(string), usage *tokenUsage) (string, error) {
	scanner := bufio.NewScanner(io.LimitReader(r, 16<<20))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var answer, event strings.Builder
	var last time.Time
	ended, done := false, false
	appendText := func(text string) error {
		if len(text) > 2<<20-answer.Len() {
			return errors.New("回复过长")
		}
		answer.WriteString(text)
		return nil
	}
	flush := func() error {
		s := event.String()
		event.Reset()
		if s == "" {
			return nil
		}
		if s == "[DONE]" {
			ended, done = true, true
			return nil
		}
		var chunk struct {
			Usage    apiUsage
			Message  struct{ Usage apiUsage }
			Response struct {
				Usage      apiUsage
				Status     string
				Incomplete incompleteDetails `json:"incomplete_details"`
			}
			Type    string
			Delta   json.RawMessage
			Error   json.RawMessage
			Choices []struct {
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
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return errStreamInterrupted
		}
		if err := modelFinishError(chunk.Type, chunk.Response.Incomplete.Reason); err != nil {
			return err
		}
		if chunk.Type == "response.completed" {
			if err := modelFinishError(chunk.Response.Status, ""); err != nil {
				return err
			}
		}
		if chunk.Type == "response.completed" || chunk.Type == "message_stop" {
			ended, done = true, true
		}
		if len(chunk.Choices) > 0 {
			if err := appendText(chunk.Choices[0].Delta.Content); err != nil {
				return err
			}
			if reason := chunk.Choices[0].Finish; reason != nil && *reason != "" {
				if err := modelFinishError("", *reason); err != nil {
					return err
				}
				// Chat Completions can still send a usage-only event before [DONE].
				ended = true
			}
		} else {
			switch chunk.Type {
			case "message_delta":
				var d struct {
					StopReason string `json:"stop_reason"`
				}
				if len(chunk.Delta) > 0 {
					if err := json.Unmarshal(chunk.Delta, &d); err != nil {
						return err
					}
					if err := modelFinishError("", d.StopReason); err != nil {
						return err
					}
				}
			case "content_block_delta":
				var d struct{ Text string }
				if e := json.Unmarshal(chunk.Delta, &d); e != nil {
					return e
				}
				if err := appendText(d.Text); err != nil {
					return err
				}
			case "response.output_text.delta":
				var t string
				if e := json.Unmarshal(chunk.Delta, &t); e != nil {
					return e
				}
				if err := appendText(t); err != nil {
					return err
				}
			}
		}

		if update != nil && answer.Len() > 0 && time.Since(last) >= 100*time.Millisecond {
			update(answer.String())
			last = time.Now()
		}
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if e := flush(); e != nil {
				return answer.String(), e
			}
			if done {
				break
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			if event.Len() > 0 {
				event.WriteByte('\n')
			}
			event.WriteString(strings.TrimPrefix(v, " "))
			if event.Len() > 1<<20 {
				return answer.String(), errors.New("回复过长")
			}
		}
	}
	if e := scanner.Err(); !done && e != nil {
		return answer.String(), e
	}
	if e := flush(); e != nil {
		return answer.String(), e
	}
	if !ended || answer.Len() == 0 {
		return answer.String(), errStreamInterrupted
	}
	return answer.String(), nil
}
