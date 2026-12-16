package toolbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

func FormatJSON(input string, compact bool) (string, error) {
	var out bytes.Buffer
	var err error
	if compact {
		err = json.Compact(&out, []byte(input))
	} else {
		input = strings.TrimSpace(input)
		// Each structural separator can add an indented line outside strings.
		// Bound the formatted size before json.Indent allocates the result.
		depth, budget := 0, (1<<20)-len(input)
		for i := 0; i < len(input); i++ {
			switch input[i] {
			case '"':
				for i++; i < len(input) && input[i] != '"'; i++ {
					if input[i] == '\\' {
						i++
					}
				}
			case '{', '[':
				depth++
				budget -= 1 + 2*depth
			case '}', ']':
				depth = max(0, depth-1)
				budget -= 1 + 2*depth
			case ',':
				budget -= 1 + 2*depth
			case ':':
				budget--
			}
			if budget < 0 {
				return "", errors.New("输入内容过长")
			}
		}
		err = json.Indent(&out, []byte(input), "", "  ")
	}
	if err != nil {
		return "", errors.New("JSON格式无效")
	}
	return out.String(), nil
}
