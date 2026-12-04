package main

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

func toolboxXML(input string, compact bool) (string, error) {
	if len(input) > toolboxTextLimit {
		return "", errors.New("输入内容过长")
	}
	invalid := errors.New("XML格式无效")
	input = strings.TrimPrefix(input, "\uFEFF")
	decoder := xml.NewDecoder(strings.NewReader(input))

	// Keep source slices so prefixes, entities and CDATA survive formatting.
	type piece struct {
		text          string
		parent, depth int
		whitespace    bool
	}
	type element struct {
		parent   int
		children bool
		preserve bool
	}
	elements := []element{{}}
	stack := []int{0}
	var pieces []piece
	start := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", invalid
		}
		end := int(decoder.InputOffset())
		parent := stack[len(stack)-1]
		part := piece{text: input[start:end], parent: parent, depth: len(stack) - 1}
		switch token := token.(type) {
		case xml.StartElement:
			if parent == 0 && elements[0].children {
				return "", invalid
			}
			elements[parent].children = true
			node := element{parent: parent}
			for _, attribute := range token.Attr {
				if attribute.Name.Space == "http://www.w3.org/XML/1998/namespace" && attribute.Name.Local == "space" && attribute.Value == "preserve" {
					node.preserve = true
				}
			}
			stack = append(stack, len(elements))
			elements = append(elements, node)
		case xml.EndElement:
			part.depth--
			stack = stack[:len(stack)-1]
		case xml.CharData:
			part.whitespace = strings.Trim(part.text, " \t\r\n") == ""
			if parent == 0 && !part.whitespace {
				return "", invalid
			}
			// A same-line space can separate words in two adjacent elements.
			if parent != 0 && (!part.whitespace || !strings.ContainsAny(part.text, "\r\n")) {
				elements[parent].preserve = true
			}
		}
		// The decoder also emits an end token for a self-closing element.
		if start != end {
			pieces = append(pieces, part)
		}
		start = end
	}
	if !elements[0].children {
		return "", invalid
	}
	for i := 1; i < len(elements); i++ {
		node := &elements[i]
		node.preserve = node.preserve || !node.children || elements[node.parent].preserve
	}

	var out strings.Builder
	out.Grow(len(input))
	for _, part := range pieces {
		preserve := elements[part.parent].preserve
		if part.whitespace && !preserve {
			continue
		}
		indent := !compact && !preserve && out.Len() != 0
		additional := len(part.text)
		if indent {
			additional += 1 + 2*part.depth
		}
		if out.Len()+additional > 1<<20 {
			return "", errors.New("输入内容过长")
		}
		if indent {
			out.WriteByte('\n')
			out.WriteString(strings.Repeat("  ", part.depth))
		}
		out.WriteString(part.text)
	}
	return out.String(), nil
}
