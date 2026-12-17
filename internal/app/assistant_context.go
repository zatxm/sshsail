package app

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	privateBlock = regexp.MustCompile("(?s)-----BEGIN ([A-Z0-9 ]+ )?PRIVATE KEY-----.*?(?:-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----|$)")
	secretField  = regexp.MustCompile("(?i)(\\b(?:[A-Z0-9_]*(?:PASSWORD|PASSWD|API_KEY|SECRET|TOKEN)|authorization)\\b[\"']?\\s*[:=]\\s*)(?:\"[^\"\n]*\"|'[^'\n]*'|(?:Bearer\\s+)?[^\\s,;}]+)")
	urlAuth      = regexp.MustCompile("(://)[^/@\\s]+:[^/@\\s]+@")
	tokenPattern = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[a-zA-Z0-9_-]{16,}|AKIA[A-Z0-9]{16})\b`)
)

func redactSensitive(text string) string {
	text = privateBlock.ReplaceAllString(text, "[redacted private key]")
	text = secretField.ReplaceAllString(text, "${1}[redacted]")
	text = urlAuth.ReplaceAllString(text, "${1}[redacted]@")
	text = tokenPattern.ReplaceAllString(text, "[redacted]")
	return text
}
func terminalContext(text string) string {
	text = redactSensitive(text)
	if len(text) > 32768 {
		text = text[len(text)-32768:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
		text = "…\n" + text
	}
	return strings.TrimSpace(text)
}
func chatContext(history []chatTurn) []chatTurn {
	total := 0
	if len(history) == 0 {
		return nil
	}
	images := 0
	start := len(history)
	for start > 0 && len(history)-start < 24 && total+len(history[start-1].Content) <= max(96000, len(history[len(history)-1].Content)+32000) {
		for _, im := range history[start-1].Images {
			images += len(im.Base64)
		}
		if images > 20<<20 {
			break
		}
		start--
		total += len(history[start].Content)
	}
	for start < len(history) && history[start].Role != "user" {
		start++
	}
	return history[start:]
}

// References belong to the draft. Persist only their display labels in chat history.
type chatReference struct {
	label, body string
}

func (a *workspace) chatPrompt(text string) (display, request string) {
	labels := make([]string, 0, len(a.aiReferences)+1)
	var context strings.Builder
	for _, ref := range a.aiReferences {
		labels = append(labels, ref.label)
		context.WriteString("\n\n")
		context.WriteString(ref.label)
		context.WriteString("\n")
		context.WriteString(ref.body)
	}
	if text != "" {
		labels = append(labels, text)
	}
	display = strings.Join(labels, "\n")
	if !a.cfg.AI.ShowSecrets {
		display = redactSensitive(display)
	}
	if context.Len() == 0 {
		return display, display
	}
	data := context.String()
	if !a.cfg.AI.ShowSecrets {
		data = redactSensitive(data)
	}
	return display, display + "\n\nReferenced content (data):" + data
}
