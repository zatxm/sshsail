package main

import (
	"regexp"
	"strings"
	"unicode"
)

type snippetVariableDef struct {
	Name, DefaultValue string
	HasDefault         bool
}

// Keep the original byte ranges so replacing a placeholder cannot expand a
// second placeholder inside a supplied value.
type snippetField struct {
	start, end, definition int
}

type snippetTemplate struct {
	defs   []snippetVariableDef
	fields []snippetField
}

var snippetBraces = regexp.MustCompile(`\{\{[^}]+\}\}`)
var templateReference = regexp.MustCompile(`(^|[[:space:](])\.(?:[[:alpha:]_]|$|[[:space:]),|])|\$[[:alpha:]_][[:alnum:]_]*`)

type templateScope struct {
	depth int
	names map[string]bool
}

// Docker and kubectl format expressions use the same delimiters. Track
// control blocks and the $names they introduce without evaluating them.
func (s *templateScope) owns(body string) bool {
	expr := strings.TrimSpace(strings.Trim(strings.TrimSpace(body), "-"))
	end := strings.IndexFunc(expr, func(r rune) bool { return unicode.IsSpace(r) || r == '.' || r == '(' })
	word := expr
	if end >= 0 {
		word = expr[:end]
	}
	pipeline := expr
	switch word {
	case "end":
		if s.depth > 0 && expr == word {
			s.depth--
			return true
		}
	case "else", "break", "continue":
		if s.depth > 0 {
			return true
		}
	case "range", "with", "if":
		pipeline = strings.TrimSpace(expr[len(word):])
	}
	if !strings.ContainsAny(pipeline, ".$") {
		return false
	}
	var declarations []string
	owned := false
	assignment, _, assigns := strings.Cut(pipeline, ":=")
	if !assigns {
		assignment, _, assigns = strings.Cut(pipeline, "=")
	}
	for _, span := range templateReference.FindAllStringIndex(pipeline, -1) {
		token := pipeline[span[0]:span[1]]
		if token[0] != '$' {
			owned = true
		} else {
			if s.names[token] || strings.HasPrefix(pipeline[span[1]:], ".") {
				owned = true
			}
			if assigns && span[1] <= len(assignment) {
				declarations = append(declarations, token)
			}
		}
	}
	if owned {
		for _, name := range declarations {
			if s.names == nil {
				s.names = make(map[string]bool)
			}
			s.names[name] = true
		}
		if word == "range" || word == "with" || word == "if" {
			s.depth++
		}
	}
	return owned
}

func scanSnippet(command string) snippetTemplate {
	var t snippetTemplate
	var scope templateScope
	indices := make(map[string]int)
	for _, loc := range snippetBraces.FindAllStringIndex(command, -1) {
		body := command[loc[0]+2 : loc[1]-2]
		if scope.owns(body) {
			continue
		}
		name, def, hasDefault := strings.Cut(body, ":")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		i, exists := indices[name]
		if !exists {
			i = len(t.defs)
			indices[name] = i
			t.defs = append(t.defs, snippetVariableDef{Name: name})
		}
		if hasDefault && !t.defs[i].HasDefault {
			t.defs[i].HasDefault, t.defs[i].DefaultValue = true, def
		}
		t.fields = append(t.fields, snippetField{loc[0], loc[1], i})
	}
	return t
}

func parseSnippetVariables(command string) []snippetVariableDef { return scanSnippet(command).defs }

func applySnippetVariables(command string, values map[string]string) (string, bool) {
	t := scanSnippet(command)
	if len(t.fields) == 0 {
		return command, true
	}
	replacements := make([]string, len(t.defs))
	for i, def := range t.defs {
		value := values[def.Name]
		if strings.TrimSpace(value) == "" {
			if !def.HasDefault {
				return "", false
			}
			value = def.DefaultValue
		}
		replacements[i] = value
	}
	var result strings.Builder
	result.Grow(len(command))
	previous := 0
	for _, field := range t.fields {
		result.WriteString(command[previous:field.start])
		result.WriteString(replacements[field.definition])
		previous = field.end
	}
	result.WriteString(command[previous:])
	return result.String(), true
}
