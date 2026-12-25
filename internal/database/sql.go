package database

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
)

var compiledSQLCache sync.Map

type compiledSQLKey struct {
	dialect string
	query   string
}

type token struct {
	text string
	kind byte
}

// lexSQL understands quoted SQL, escaped quotes and comments. Values and
// comments are never searched or rewritten as SQL syntax.
func lexSQL(query string) ([]token, error) {
	var out []token
	for i := 0; i < len(query); {
		start := i
		c := query[i]
		if c == '$' {
			end := i + 1
			for end < len(query) && (query[end] == '_' || query[end] >= 'a' && query[end] <= 'z' || query[end] >= 'A' && query[end] <= 'Z' || end > i+1 && query[end] >= '0' && query[end] <= '9') {
				end++
			}
			if end < len(query) && query[end] == '$' {
				delimiter := query[i : end+1]
				close := strings.Index(query[end+1:], delimiter)
				if close < 0 {
					return nil, errors.New("unterminated SQL dollar quote")
				}
				i = end + 1 + close + len(delimiter)
				out = append(out, token{query[start:i], 'q'})
				continue
			}
		}
		switch {
		case c == '\'' || c == '"' || c == '`':
			i++
			closed := false
			for i < len(query) {
				if query[i] == c {
					if i+1 < len(query) && query[i+1] == c {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, errors.New("unterminated SQL quote")
			}
			out = append(out, token{query[start:i], 'q'})
		case c == '-' && i+1 < len(query) && query[i+1] == '-':
			i += 2
			for i < len(query) && query[i] != '\n' {
				i++
			}
			out = append(out, token{query[start:i], 'c'})
		case c == '/' && i+1 < len(query) && query[i+1] == '*':
			i += 2
			for i+1 < len(query) && (query[i] != '*' || query[i+1] != '/') {
				i++
			}
			if i+1 >= len(query) {
				return nil, errors.New("unterminated SQL comment")
			}
			i += 2
			out = append(out, token{query[start:i], 'c'})
		case unicode.IsSpace(rune(c)):
			i++
			for i < len(query) && unicode.IsSpace(rune(query[i])) {
				i++
			}
			out = append(out, token{query[start:i], 's'})
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			i++
			for i < len(query) {
				v := query[i]
				if !(v == '_' || v >= 'a' && v <= 'z' || v >= 'A' && v <= 'Z' || v >= '0' && v <= '9') {
					break
				}
				i++
			}
			out = append(out, token{query[start:i], 'w'})
		case c >= '0' && c <= '9':
			i++
			for i < len(query) && query[i] >= '0' && query[i] <= '9' {
				i++
			}
			out = append(out, token{query[start:i], 'n'})
		case i+1 < len(query) && (query[i:i+2] == "<>" || query[i:i+2] == "<=" || query[i:i+2] == ">=" || query[i:i+2] == "!=" || query[i:i+2] == "||" || query[i:i+2] == "::"):
			i += 2
			out = append(out, token{query[start:i], 'p'})
		default:
			i++
			out = append(out, token{query[start:i], 'p'})
		}
	}
	return out, nil
}
func compact(tokens []token) []token {
	var out []token
	for _, t := range tokens {
		if t.kind != 's' && t.kind != 'c' {
			out = append(out, t)
		}
	}
	return out
}
func joinTokens(tokens []token) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString(t.text)
	}
	return b.String()
}
func splitSQL(query string) ([]string, error) {
	tokens, err := lexSQL(query)
	if err != nil {
		return nil, err
	}
	var result []string
	start := 0
	for i, t := range tokens {
		if t.kind == 'p' && t.text == ";" {
			if s := strings.TrimSpace(joinTokens(tokens[start:i])); s != "" {
				result = append(result, s)
			}
			start = i + 1
		}
	}
	if s := strings.TrimSpace(joinTokens(tokens[start:])); s != "" {
		result = append(result, s)
	}
	return result, nil
}
func compileSQL(query, dialect string) (string, error) {
	key := compiledSQLKey{dialect: dialect, query: query}
	if cached, ok := compiledSQLCache.Load(key); ok {
		return cached.(string), nil
	}
	tokens, err := lexSQL(query)
	if err != nil {
		return "", err
	}
	parameter := 0
	for i, t := range tokens {
		if t.kind == 'p' && t.text == "?" && dialect == "postgres" {
			parameter++
			tokens[i].text = fmt.Sprintf("$%d", parameter)
		}
		if t.kind == 'w' && t.text == "key" {
			if dialect == "mysql" {
				tokens[i].text = "`key`"
			} else {
				tokens[i].text = "\"key\""
			}
		}
	}
	out := joinTokens(tokens)
	if len(query) <= 4096 {
		compiledSQLCache.Store(key, out)
	}
	return out, nil
}

func identifier(value string) bool {
	if value == "" {
		return false
	}
	for i, c := range value {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func quote(value, dialect string) string {
	if !identifier(value) {
		panic("invalid SQL identifier")
	}
	if dialect == "mysql" {
		return "`" + value + "`"
	}
	return "\"" + value + "\""
}
