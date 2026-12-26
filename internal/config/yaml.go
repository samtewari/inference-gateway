package config

import (
	"fmt"
	"strconv"
	"strings"
)

type yamlItem struct {
	key    string
	value  string
	isSeq  bool
	scalar bool
	indent int
	line   int
}

func parseSimpleYAML(data []byte) (map[string]any, error) {
	lines := strings.Split(string(data), "\n")
	items := make([]yamlItem, 0, len(lines))
	for i, raw := range lines {
		lineNo := i + 1
		cleaned := stripYAMLComment(raw)
		if strings.TrimSpace(cleaned) == "" {
			continue
		}
		if strings.HasPrefix(cleaned, "\t") {
			return nil, fmt.Errorf("line %d: tabs are not allowed for indentation", lineNo)
		}
		indent := countLeadingSpaces(cleaned)
		trimmed := strings.TrimSpace(cleaned)
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			rest := ""
			if len(trimmed) > 2 {
				rest = strings.TrimSpace(trimmed[2:])
			}
			if k, v, ok := splitYAMLKeyValue(rest); ok {
				items = append(items, yamlItem{
					key:    k,
					value:  v,
					isSeq:  true,
					indent: indent,
					line:   lineNo,
				})
			} else {
				items = append(items, yamlItem{
					value:  unquoteYAML(rest),
					isSeq:  true,
					scalar: true,
					indent: indent,
					line:   lineNo,
				})
			}
			continue
		}
		k, v, ok := splitYAMLKeyValue(trimmed)
		if !ok {
			return nil, fmt.Errorf("line %d: expected key: value", lineNo)
		}
		items = append(items, yamlItem{
			key:    k,
			value:  v,
			indent: indent,
			line:   lineNo,
		})
	}
	if len(items) == 0 {
		return map[string]any{}, nil
	}
	if items[0].isSeq {
		return nil, fmt.Errorf("line %d: top-level YAML document must be a mapping", items[0].line)
	}
	m, next, err := parseYAMLMap(items, 0, items[0].indent)
	if err != nil {
		return nil, err
	}
	if next != len(items) {
		return nil, fmt.Errorf("line %d: unexpected indentation", items[next].line)
	}
	return m, nil
}

func parseYAMLMap(items []yamlItem, idx int, indent int) (map[string]any, int, error) {
	result := make(map[string]any)
	for idx < len(items) {
		item := items[idx]
		if item.indent < indent {
			break
		}
		if item.indent > indent {
			return nil, 0, fmt.Errorf("line %d: unexpected indentation", item.line)
		}
		if item.isSeq {
			return nil, 0, fmt.Errorf("line %d: unexpected sequence item", item.line)
		}
		idx++
		if item.value == "" {
			if idx < len(items) && items[idx].indent > indent {
				if items[idx].isSeq {
					seq, next, err := parseYAMLSeq(items, idx, items[idx].indent)
					if err != nil {
						return nil, 0, err
					}
					result[item.key] = seq
					idx = next
				} else {
					sub, next, err := parseYAMLMap(items, idx, items[idx].indent)
					if err != nil {
						return nil, 0, err
					}
					result[item.key] = sub
					idx = next
				}
				continue
			}
			result[item.key] = ""
			continue
		}
		result[item.key] = unquoteYAML(item.value)
	}
	return result, idx, nil
}

func parseYAMLSeq(items []yamlItem, idx int, indent int) ([]any, int, error) {
	result := make([]any, 0)
	for idx < len(items) {
		item := items[idx]
		if item.indent < indent {
			break
		}
		if item.indent > indent {
			return nil, 0, fmt.Errorf("line %d: unexpected sequence indentation", item.line)
		}
		if !item.isSeq {
			break
		}
		idx++
		if item.scalar {
			result = append(result, item.value)
			continue
		}
		entry := make(map[string]any)
		entry[item.key] = unquoteYAML(item.value)
		childIndent := indent + 2
		if idx < len(items) && items[idx].indent > indent && !items[idx].isSeq {
			childIndent = items[idx].indent
			sub, next, err := parseYAMLMap(items, idx, childIndent)
			if err != nil {
				return nil, 0, err
			}
			for k, v := range sub {
				entry[k] = v
			}
			idx = next
		}
		result = append(result, entry)
	}
	return result, idx, nil
}

func stripYAMLComment(s string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '#' {
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return s[:i]
			}
		}
	}
	return s
}

func countLeadingSpaces(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' {
			return i
		}
	}
	return len(s)
}

func splitYAMLKeyValue(s string) (string, string, bool) {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == ':' && (i+1 == len(s) || s[i+1] == ' ') {
			key := strings.TrimSpace(s[:i])
			if key == "" {
				return "", "", false
			}
			val := strings.TrimSpace(s[i+1:])
			return key, val, true
		}
	}
	return "", "", false
}

func unquoteYAML(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}
