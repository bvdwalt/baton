// Package shellquote matches Python's shlex exactly, because older history is matched by text that shlex wrote.
package shellquote

import (
	"errors"
	"regexp"
	"strings"
)

var (
	safe = regexp.MustCompile(`^[a-zA-Z0-9@%+=:,./_-]+$`)

	ErrUnterminated = errors.New("unterminated quote or escape")
)

func Join(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = quote(arg)
	}
	return strings.Join(quoted, " ")
}

func quote(arg string) string {
	if safe.MatchString(arg) {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
}

func Split(line string) ([]string, error) {
	var (
		args   []string
		word   strings.Builder
		inWord bool
	)
	for i := 0; i < len(line); i++ {
		switch c := line[i]; c {
		case ' ', '\t', '\r', '\n':
			if inWord {
				args = append(args, word.String())
				word.Reset()
				inWord = false
			}
		case '\\':
			i++
			if i == len(line) {
				return nil, ErrUnterminated
			}
			word.WriteByte(line[i])
			inWord = true
		case '\'', '"':
			end := closingQuote(line, i)
			if end < 0 {
				return nil, ErrUnterminated
			}
			text := line[i+1 : end]
			if c == '"' {
				text = unescape(text)
			}
			word.WriteString(text)
			inWord = true
			i = end
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		args = append(args, word.String())
	}
	return args, nil
}

func closingQuote(line string, open int) int {
	for i := open + 1; i < len(line); i++ {
		switch {
		case line[i] == line[open]:
			return i
		case line[i] == '\\' && line[open] == '"':
			i++
		}
	}
	return -1
}

func unescape(text string) string {
	return strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(text)
}
