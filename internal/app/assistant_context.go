package app

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	privateBlock = regexp.MustCompile("(?s)-----BEGIN ([A-Z0-9 ]+ )?PRIVATE KEY-----.*?(?:-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----|$)")
	secretField  = regexp.MustCompile("(?i)(\\b(?:[A-Z0-9_]*(?:PASSWORD|PASSWD|API[-_]?KEY|SECRET|TOKEN)|authorization)\\b[\"']?\\s*[:=]\\s*)(?:\"[^\"\n]*\"|'[^'\n]*'|(?:(?:Bearer|Basic)\\s+)?[^\\s,;}]+)")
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
		if history[start].ContextStart {
			break
		}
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

// Bind history to the configured destination, independently of model choice.
// Only the digest is stored. Endpoint URLs and CLI paths stay in provider settings.
func (p aiProvider) chatSource() string {
	target := p.Endpoint
	if p.cli() {
		target = p.CLIPath
	}
	return shaText([]byte(p.ID + "\x00" + p.Kind + "\x00" + target))
}

func (a *workspace) differentChatSource(source string) bool {
	return len(a.aiChat) > 0 && a.aiChatSource != "" && a.aiChatSource != source
}

// Preview and submission share this path. Never rewrite saved messages when
// applying today's privacy settings to an older conversation.
func (a *workspace) prepareChat(text string, images []chatImage, includeHistory bool) (history, turns []chatTurn, err error) {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 && len(a.aiReferences) == 0 {
		return nil, nil, errors.New("请输入问题")
	}
	prompt, expanded := a.chatPrompt(text)
	if len(expanded) > (a.cfg.AI.attachmentLimit()<<20)+65536 {
		return nil, nil, errors.New("问题过长")
	}
	question := chatTurn{Role: "user", Content: prompt, Images: slices.Clone(images), ContextStart: !includeHistory && len(a.aiChat) > 0}
	history = append(slices.Clone(a.aiChat), question)
	for len(history) > 1 && history[0].Role != "user" {
		history = history[1:]
	}
	turns = slices.Clone(chatContext(history))
	if len(turns) == 0 {
		return nil, nil, errors.New("问题过长")
	}
	if !a.cfg.AI.ShowSecrets {
		for i := range turns[:len(turns)-1] {
			turns[i].Content = redactSensitive(turns[i].Content)
		}
	}
	turns[len(turns)-1].Content = expanded
	return history, turns, nil
}
