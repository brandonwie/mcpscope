package renderer

import (
	"errors"
	"sort"
	"strconv"
	"strings"
)

// CodexProjectPaths returns sorted unique paths from `[projects.<path>]` tables in a Codex config.toml.
func CodexProjectPaths(src string) ([]string, error) {
	doc, err := parseCodex(src)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var paths []string
	for _, part := range doc.parts {
		_, code, err := statement(part.raw)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(code, "[") || strings.HasPrefix(code, "[[") {
			continue
		}
		path, rest, err := parseKeys(code[1:])
		if err != nil || rest != "]" {
			continue
		}
		if len(path) == 2 && path[0] == "projects" && strings.TrimSpace(path[1]) != "" {
			if !seen[path[1]] {
				seen[path[1]] = true
				paths = append(paths, path[1])
			}
		}
	}
	sort.Strings(paths)
	return paths, nil
}

// CodexServerText returns only the raw mcp_servers tables of a Codex config, so a
// caller can tell an MCP change from any other edit to the same file.
func CodexServerText(src string) (string, error) {
	doc, err := parseCodex(src)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, part := range doc.parts {
		if part.id != "" {
			b.WriteString(strings.TrimSpace(part.raw))
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

// CodexServerTables uses the editor's statement boundaries so discovery and
// removal agree even when comments or strings contain table-like text.
func CodexServerTables(src string) (map[string]any, error) { return codexTables(src, false) }

// codexTables also notes which other settings a table has when all of them count.
func codexTables(src string, all bool) (map[string]any, error) {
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
		if code == "" {
			continue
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
			if all {
				obj[path[0]] = true
			}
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

func parseTOMLStringToken(s string) (string, string, error) {
	invalid := errors.New("unsupported Codex MCP string")
	if strings.HasPrefix(s, `"""`) {
		rest := s[3:]
		if strings.HasPrefix(rest, "\r\n") {
			rest = rest[2:]
		} else if strings.HasPrefix(rest, "\n") {
			rest = rest[1:]
		}
		var b strings.Builder
		for i := 0; i < len(rest); i++ {
			if rest[i] == '"' && strings.HasPrefix(rest[i:], `"""`) {
				// Handle up to 2 extra quotes at the end of a multiline basic string.
				end := i + 3
				for end < len(rest) && rest[end] == '"' && end-(i+3) < 2 {
					b.WriteByte('"')
					end++
				}
				return b.String(), strings.TrimSpace(rest[end:]), nil
			}
			if rest[i] == '\\' && i+1 < len(rest) {
				next := rest[i+1]
				if next == '\n' || next == '\r' || next == ' ' || next == '\t' {
					// Line-ending backslash trims whitespace and newlines.
					j := i + 1
					for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t') {
						j++
					}
					if j < len(rest) && (rest[j] == '\n' || rest[j] == '\r') {
						for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t' || rest[j] == '\n' || rest[j] == '\r') {
							j++
						}
						i = j - 1
						continue
					}
				}
				switch next {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				default:
					return "", "", invalid
				}
				i++
				continue
			}
			b.WriteByte(rest[i])
		}
		return "", "", invalid
	}
	if strings.HasPrefix(s, `'''`) {
		rest := s[3:]
		if strings.HasPrefix(rest, "\r\n") {
			rest = rest[2:]
		} else if strings.HasPrefix(rest, "\n") {
			rest = rest[1:]
		}
		idx := strings.Index(rest, `'''`)
		if idx < 0 {
			return "", "", invalid
		}
		val := rest[:idx]
		end := idx + 3
		for end < len(rest) && rest[end] == '\'' && end-(idx+3) < 2 {
			val += "'"
			end++
		}
		return val, strings.TrimSpace(rest[end:]), nil
	}
	m := keyPart.FindStringSubmatch(s)
	if m == nil {
		return "", "", invalid
	}
	var v string
	switch m[1][0] {
	case '"':
		var err error
		v, err = strconv.Unquote(m[1])
		if err != nil {
			return "", "", invalid
		}
	case '\'':
		v = m[1][1 : len(m[1])-1]
	default:
		return "", "", invalid
	}
	return v, strings.TrimSpace(s[len(m[0]):]), nil
}

// Decode only the string, boolean, string-list and string-table forms used
// by MCP settings. Refuse ambiguous syntax instead of dropping credentials.
func codexValue(s string) (any, error) {
	invalid := errors.New("unsupported Codex MCP value")
	s = strings.TrimSpace(s)
	if s == "true" || s == "false" {
		return s == "true", nil
	}
	array := strings.HasPrefix(s, "[")
	table := strings.HasPrefix(s, "{")
	if array {
		if !strings.HasSuffix(s, "]") {
			return nil, invalid
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	} else if table {
		if !strings.HasSuffix(s, "}") {
			return nil, invalid
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	values := []any{}
	fields := map[string]any{}
	skipArrayComments := func(in string) string {
		in = strings.TrimSpace(in)
		for array && strings.HasPrefix(in, "#") {
			_, after, found := strings.Cut(in, "\n")
			if !found {
				return ""
			}
			in = strings.TrimSpace(after)
		}
		return in
	}
	for {
		s = skipArrayComments(s)
		if s == "" {
			break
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
		v, rest, err := parseTOMLStringToken(s)
		if err != nil {
			return nil, invalid
		}
		s = rest
		if !array && !table {
			if s != "" {
				return nil, invalid
			}
			return v, nil
		}
		if table {
			fields[key] = v
		} else {
			values = append(values, v)
		}
		s = skipArrayComments(s)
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
