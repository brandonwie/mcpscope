package renderer

import (
	"errors"
	"strconv"
	"strings"
)

// CodexServerTables uses the editor's statement boundaries so discovery and
// removal agree even when comments or strings contain table-like text.
func CodexServerTables(src string) (map[string]any, error) {
	doc, err := parseCodex(src)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	var table []string
	for _, part := range doc.parts {
		if part.id == "" {
			continue
		}
		_, code, err := statement(part.raw)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(code, "[") {
			path, _, err := parseKeys(code[1:])
			if err != nil {
				return nil, err
			}
			table = path[2:]
			continue
		}
		keys, rest, err := parseKeys(code)
		if err != nil {
			return nil, err
		}
		path := append(table, keys...)
		if out[part.id] == nil {
			out[part.id] = map[string]any{}
		}
		obj := out[part.id].(map[string]any)
		switch path[0] {
		case "enabled", "disabled", "url", "command", "args", "env", "http_headers", "headers":
		case "env_http_headers", "bearer_token_env_var", "oauth", "bearer_token":
			obj["oauth"] = true
			continue
		default:
			continue
		}
		for _, key := range path[:len(path)-1] {
			if obj[key] == nil {
				obj[key] = map[string]any{}
			}
			var ok bool
			obj, ok = obj[key].(map[string]any)
			if !ok {
				return nil, errors.New("invalid Codex table")
			}
		}
		val, err := codexValue(strings.TrimSpace(rest[1:]))
		if err != nil {
			return nil, err
		}
		obj[path[len(path)-1]] = val
	}
	return out, nil
}

// Decode only the string, boolean, string-list and string-table forms used
// by MCP settings. Refuse ambiguous syntax instead of dropping credentials.
func codexValue(s string) (any, error) {
	if s == "true" || s == "false" {
		return s == "true", nil
	}
	array, table := strings.HasPrefix(s, "["), strings.HasPrefix(s, "{")
	if array || table {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	values := []string{}
	fields := map[string]any{}
	invalid := errors.New("unsupported Codex MCP value")
	for s != "" {
		if strings.HasPrefix(s, "#") && array {
			_, s, _ = strings.Cut(s, "\n")
			s = strings.TrimSpace(s)
			continue
		}
		key := ""
		if table {
			path, rest, err := parseKeys(s)
			if err != nil || len(path) != 1 || !strings.HasPrefix(rest, "=") {
				return nil, invalid
			}
			key = path[0]
			s = strings.TrimSpace(rest[1:])
		}
		m := keyPart.FindStringSubmatch(s)
		if m == nil {
			return nil, invalid
		}
		var v string
		switch m[1][0] {
		case '"':
			var err error
			v, err = strconv.Unquote(m[1])
			if err != nil {
				return nil, invalid
			}
		case '\'':
			v = m[1][1 : len(m[1])-1]
		default:
			return nil, invalid
		}
		s = s[len(m[0]):]
		if !array && !table && s == "" {
			return v, nil
		}
		if table {
			fields[key] = v
		} else {
			values = append(values, v)
		}
		if s != "" {
			if s[0] != ',' {
				return nil, invalid
			}
			s = strings.TrimSpace(s[1:])
		}
	}
	if array {
		return values, nil
	}
	if table {
		return fields, nil
	}
	return nil, invalid
}
