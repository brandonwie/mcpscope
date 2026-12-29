package renderer

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

// Consume one logical TOML statement. A bracket inside a quoted value,
// comment, array or multiline string can never introduce a new table.
// A byte order mark says nothing, as a comment does.
func statement(src string) (raw, code string, err error) {
	if strings.HasPrefix(src, scanner.ByteOrderMark) {
		return scanner.ByteOrderMark, "", nil
	}
	var quote byte
	var stack []byte
	multi := false
	end := -1
	for i := 0; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
				continue
			}
			if c == '\n' && !multi {
				return "", "", fmt.Errorf("newline in quoted TOML value")
			}
			if c == quote {
				if multi {
					n := 1
					for i+n < len(src) && src[i+n] == quote {
						n++
					}
					if n < 3 {
						continue
					}
					if n > 5 {
						return "", "", fmt.Errorf("invalid TOML quote sequence")
					}
					i += n - 1
				}
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			multi = i+2 < len(src) && src[i+1] == c && src[i+2] == c
			if multi {
				i += 2
			}
		case '[', '{':
			stack = append(stack, c)
		case ']', '}':
			if len(stack) == 0 || stack[len(stack)-1]+2 != c {
				return "", "", fmt.Errorf("unbalanced TOML delimiter")
			}
			stack = stack[:len(stack)-1]
		case '#':
			if len(stack) == 0 {
				end = i
			}
			for i+1 < len(src) && src[i+1] != '\n' {
				i++
			}
		case '\n':
			if len(stack) == 0 {
				if end < 0 {
					end = i
				}
				return src[:i+1], strings.TrimSpace(src[:end]), nil
			}
		}
	}
	if len(stack) > 0 || quote != 0 {
		return "", "", fmt.Errorf("unterminated TOML statement")
	}
	if end < 0 {
		end = len(src)
	}
	return src, strings.TrimSpace(src[:end]), nil
}

var keyPart = regexp.MustCompile("^([a-zA-Z0-9_-]+|'[^'\\n]*'|\"(?:[^\"\\\\\\n]|\\\\.)*\")\\s*")

func parseKeys(s string) ([]string, string, error) {
	var path []string
	for {
		s = strings.TrimSpace(s)
		match := keyPart.FindStringSubmatch(s)
		if match == nil {
			return nil, "", fmt.Errorf("unsupported TOML key")
		}
		key := match[1]
		switch key[0] {
		case '"':
			var err error
			key, err = strconv.Unquote(key)
			if err != nil {
				return nil, "", err
			}
		case '\'':
			key = key[1 : len(key)-1]
		}
		path = append(path, key)
		s = s[len(match[0]):]
		if !strings.HasPrefix(s, ".") {
			return path, s, nil
		}
		s = s[1:]
	}
}

// tomlPart is one statement. id is the server whose tables have it. When the user says that Codex may
// always use a tool, Codex saves that answer below the entry of the server. MCPScope never writes such
// an answer, so it is no part of the entry: it stays, and nobody changed the entry.
type tomlPart struct {
	raw, id string
	answer  bool
}
type tomlDoc struct {
	parts  []tomlPart
	owned  map[string]bool
	on     map[string]bool // see turnOn
	taken  []string        // the owner's tables that a takeover takes out
	marked bool
}

func parseCodex(src string) (tomlDoc, error) {
	d := tomlDoc{owned: map[string]bool{}}
	var table []string
	id, answer := "", false
	for len(src) > 0 {
		raw, code, err := statement(src)
		if err != nil {
			return d, err
		}
		src = src[len(raw):]
		line := strings.TrimSpace(raw)
		if code == "" {
			if strings.HasPrefix(line, strings.TrimSpace(codexOwnedMarkerPrefix)) {
				if d.marked {
					return d, fmt.Errorf("duplicate Codex ownership marker")
				}
				d.marked = true
				for _, name := range strings.Split(strings.TrimPrefix(line, strings.TrimSpace(codexOwnedMarkerPrefix)), ",") {
					if n := strings.TrimSpace(name); n != "" {
						d.owned[n] = true
					}
				}
				continue
			}
			if line == codexGeneratedNote {
				continue
			}
			d.parts = append(d.parts, tomlPart{raw: raw})
			continue
		}
		if code[0] == '[' {
			array := strings.HasPrefix(code, "[[")
			close := "]"
			if array {
				code = code[1:]
				close = "]]"
			}
			var rest string
			table, rest, err = parseKeys(code[1:])
			if err != nil || rest != close {
				return d, fmt.Errorf("unsupported TOML table")
			}
			id = ""
			if table[0] == "mcp_servers" {
				if array || len(table) < 2 {
					return d, fmt.Errorf("ambiguous mcp_servers table")
				}
				id = table[1]
			}
			answer = id != "" && len(table) > 2 && table[2] == "tools"
			for i := len(d.parts) - 1; answer && i >= 0 && strings.TrimSpace(d.parts[i].raw) == ""; i-- {
				d.parts[i].id, d.parts[i].answer = id, true // the empty lines above it
			}
		} else {
			keys, rest, e := parseKeys(code)
			if e != nil || !strings.HasPrefix(rest, "=") || strings.TrimSpace(rest[1:]) == "" {
				return d, fmt.Errorf("invalid TOML assignment")
			}
			if len(table) == 0 && keys[0] == "mcp_servers" {
				return d, fmt.Errorf("cannot edit inline or dotted mcp_servers")
			}
		}
		d.parts = append(d.parts, tomlPart{raw, id, answer})
	}
	return d, nil
}

// Only remove standalone B3 header comments during explicit adoption.
// Marker-like strings inside values and multiline arrays remain untouched.
func (d *tomlDoc) removeB3Markers() {
	for i, p := range d.parts {
		if isB3Mark(strings.TrimSpace(p.raw)) {
			d.parts[i].raw = ""
		}
	}
}

// giveBack takes the first settings of the owner, such as the model, out of the tables of MCPScope. Version 0.2 wrote
// its tables first and the text of the owner behind them, after an empty line, so its last table had them.
func (d *tomlDoc) giveBack() {
	apart := false
	for i, p := range d.parts {
		switch {
		case strings.HasPrefix(p.raw, "["):
			apart = false
		case p.id == "":
			apart = true
		case apart && d.owned[p.id]:
			d.parts[i].id = ""
		}
	}
}

func (d tomlDoc) without(ids map[string]bool) string {
	var b strings.Builder
	for _, p := range d.parts {
		if p.id == "" || !ids[p.id] {
			b.WriteString(p.raw)
		}
	}
	return b.String()
}

func RemoveCodexServers(src string, ids map[string]bool) (string, error) {
	d, err := parseCodex(src)
	if err != nil {
		return "", err
	}
	if d.marked {
		return "", fmt.Errorf("cannot prune managed global Codex config")
	}
	return d.without(ids), nil
}

// CodexServerEntries returns the text of each server in a Codex config.
func CodexServerEntries(src string) (map[string]string, error) {
	d, err := parseCodex(src)
	if err != nil {
		return nil, err
	}
	return d.entries(), nil
}

func (d tomlDoc) entries() map[string]string {
	entries := map[string]string{}
	for _, p := range d.parts {
		if p.id != "" {
			entries[p.id] += p.raw
		}
	}
	return entries
}

// AddCodexServers puts servers behind everything else in a Codex config, each with the text
// that CodexServerEntries returned for it. The caller knows that the names are free.
func AddCodexServers(src string, entries map[string]string) (string, error) {
	var b strings.Builder
	b.WriteString(src)
	for _, id := range sortedKeys(entries) {
		if text := b.String(); strings.TrimPrefix(text, scanner.ByteOrderMark) != "" && !strings.HasSuffix(text, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString(entries[id])
	}
	_, err := parseCodex(b.String())
	return b.String(), err
}

// table returns the entry of one server, without what Codex saved about its tools. It is nil when nobody can read it.
func (d tomlDoc) table(id string) map[string]any {
	var b strings.Builder
	for _, p := range d.parts {
		if p.id == id && !p.answer {
			b.WriteString(p.raw)
		}
	}
	servers, _ := scanner.Entries("codex", []byte(b.String()))
	entry, _ := servers[id].(map[string]any)
	return entry
}

var tomlText = regexp.MustCompile(`(?s)""".*?"""|'''.*?'''|"(?:\\.|[^"\\])*"|'[^']*'`)

// noted reports whether somebody wrote a note into the entry of a server, behind a line or in a list. It says nothing to
// Codex, but a new entry would not have it.
func (d tomlDoc) noted(id string) bool {
	return slices.ContainsFunc(d.parts, func(p tomlPart) bool {
		return p.id == id && !p.answer && strings.Contains(tomlText.ReplaceAllString(p.raw, ""), "#")
	})
}

// CodexAnswers returns just the tool decisions that Codex added to a managed
// project entry. Keep those choices with that worktree, never in the global file.
func CodexAnswers(raw []byte, id string) string {
	doc, err := parseCodex(string(raw))
	if err != nil {
		return ""
	}
	return doc.answers(id)
}

// answers returns what Codex saved about the tools of a server.
func (d tomlDoc) answers(id string) string {
	var b strings.Builder
	for _, p := range d.parts {
		if p.id == id && p.answer {
			b.WriteString(p.raw)
		}
	}
	if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
		b.WriteByte('\n')
	}
	return b.String()
}

// unowned returns those of the ids that have an entry which is not MCPScope's.
func (d tomlDoc) unowned(ids []string) []string {
	var out []string
	for _, p := range d.parts {
		if p.id != "" && !p.answer && !d.owned[p.id] && slices.Contains(ids, p.id) && !slices.Contains(out, p.id) {
			out = append(out, p.id)
		}
	}
	return out
}

// others returns the text of each server that is not MCPScope's.
func (d tomlDoc) others() map[string]json.RawMessage {
	texts, out := d.entries(), map[string]json.RawMessage{}
	for _, id := range d.unowned(sortedKeys(texts)) {
		out[id], _ = json.Marshal(texts[id])
	}
	return out
}

func (d tomlDoc) render(r *reconciler, wt string, activeNames []string, srvs map[string]manifest.ServerConfig) string {
	m, slug, localToken := r.m, r.slug, r.token
	repo := m.Repos[slug]
	activeSet := map[string]bool{}
	if repo.GatewayEnabled() {
		activeSet[manifest.GatewayServerName] = true
	}
	for _, id := range activeNames {
		activeSet[id] = true
	}
	for id := range activeSet {
		d.owned[id] = true
	}
	var ownedList []string
	for id := range d.owned {
		// A command that is off keeps its table, because Codex would load a global server with this
		// name instead. All other old tables go away.
		if activeSet[id] || offInCodex(m, repo, id) {
			ownedList = append(ownedList, id)
		}
	}
	sort.Strings(ownedList)
	var b strings.Builder
	preserved := d.without(d.owned)
	b.WriteString(preserved)
	if strings.TrimPrefix(preserved, scanner.ByteOrderMark) != "" && !strings.HasSuffix(preserved, "\n") {
		b.WriteByte('\n')
	}

	b.WriteString(codexOwnedMarkerPrefix + strings.Join(ownedList, ", ") + "\n")
	b.WriteString(codexGeneratedNote + "\n")

	for _, id := range ownedList {
		b.WriteString(fmt.Sprintf("[mcp_servers.%s]\n", formatTomlKey(id)))
		srv := srvs[id]
		if !activeSet[id] {
			// The rest of the table has to follow. Without a global server Codex would not start.
			b.WriteString("enabled = false\n")
			srv = m.Servers[id]
		} else if d.on[id] {
			b.WriteString("enabled = true\n")
		}
		if id == manifest.GatewayServerName || srv.Transport == "http" || srv.UsesDaemonStdio() {
			endpoint := m.BrokerRepoEndpointURL(slug, id, srv)
			if slug == manifest.GlobalScope {
				endpoint = m.GlobalEndpoint(id)
			}
			if id == manifest.GatewayServerName {
				endpoint = m.BrokerGatewayEndpointURL(slug)
			}
			b.WriteString(fmt.Sprintf("url = %q\n", endpoint))
			if localToken != "" {
				fmt.Fprintf(&b, "http_headers = { \"Authorization\" = %q", "Bearer "+localToken)
				if id == manifest.GatewayServerName || srv.UsesDaemonStdio() {
					fmt.Fprintf(&b, ", \"X-MCPScope-Worktree\" = %q", manifest.InHeader(wt))
				}
				b.WriteString(" }\n")
			}
		} else {
			cmd, args, env := r.stdio(id, srv)
			passed := stdio.Variables(args, env)
			env = environment("codex", srv, env)
			b.WriteString(fmt.Sprintf("command = %q\n", cmd))
			b.WriteString("args = [")
			for i, a := range args {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(fmt.Sprintf("%q", a))
			}
			b.WriteString("]\n")
			if len(env) > 0 {
				keys := make([]string, 0, len(env))
				for k := range env {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				b.WriteString("env = { ")
				for i, k := range keys {
					if i > 0 {
						b.WriteString(", ")
					}
					b.WriteString(fmt.Sprintf("%q = %q", k, env[k]))
				}
				b.WriteString(" }\n")
			}
			// Codex passes on only a few variables of its environment, and these.
			if len(passed) > 0 {
				fmt.Fprintf(&b, "env_vars = [\"%s\"]\n", strings.Join(passed, `", "`))
			}
			if srv.StartupTimeout > 0 {
				b.WriteString(fmt.Sprintf("startup_timeout_sec = %d\n", srv.StartupTimeout))
			}
		}
		answers := d.answers(id)
		if answers == "" && wt != "" && r.RestoreAnswers != nil {
			answers = r.RestoreAnswers[ConfigFile(wt, "codex")][id]
		}
		b.WriteString(answers)
	}

	return b.String()
}

// offInCodex reports whether a repository has a server that Codex starts itself, and it is off.
func offInCodex(m *manifest.Manifest, repo manifest.RepoConfig, id string) bool {
	toggle, listed := repo.Servers[id]
	srv := m.Servers[id]
	return listed && !toggle.Enabled && toggle.EffectiveExposure() == "native" && srv.EffectiveStdioMode() == "direct" && srv.AllowsVendor("codex")
}

// serverHashes returns a hash of each entry, or only of the given ones.
func (d *tomlDoc) serverHashes(ids map[string]bool) map[string]string {
	byID := map[string]*strings.Builder{}
	for _, part := range d.parts {
		if part.id != "" && !part.answer && (ids == nil || ids[part.id]) {
			b, ok := byID[part.id]
			if !ok {
				b = &strings.Builder{}
				byID[part.id] = b
			}
			b.WriteString(part.raw)
		}
	}
	out := make(map[string]string, len(byID))
	for id, b := range byID {
		out[id] = digest([]byte(strings.TrimSpace(b.String())))
	}
	return out
}

// onlyAnswers returns the servers of which a config has nothing but answers.
func (d *tomlDoc) onlyAnswers() []string {
	servers, whole := d.entries(), d.serverHashes(nil)
	maps.DeleteFunc(servers, func(id, _ string) bool { return whole[id] != "" || d.setsTools(id) })
	return sortedKeys(servers)
}

// setsTools reports whether somebody set more for the tools of a server than the answers that Codex saves.
func (d *tomlDoc) setsTools(id string) bool {
	return slices.ContainsFunc(d.parts, func(p tomlPart) bool {
		_, code, _ := statement(p.raw)
		keys, _, _ := parseKeys(code) // none in the first line of a table
		return p.id == id && p.answer && len(keys) > 0 && keys[len(keys)-1] != "approval_mode"
	})
}

// sameServers reports whether two configs have the same servers, and the same ones of MCPScope.
func (d *tomlDoc) sameServers(o tomlDoc) bool {
	return maps.Equal(d.owned, o.owned) && maps.Equal(d.serverHashes(nil), o.serverHashes(nil)) && slices.Equal(d.onlyAnswers(), o.onlyAnswers())
}

func formatTomlKey(id string) string {
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return fmt.Sprintf("%q", id)
		}
	}
	return id
}
