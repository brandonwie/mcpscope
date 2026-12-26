package renderer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The settings of the person can have a key of their own for a server. Codex puts it in the place of the one that
// MCPScope writes, so MCPScope refuses Codex. The line enabled = true would only turn on an error.
func TestAServerWithAnOwnKey(t *testing.T) {
	const entry = "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n"
	for _, tc := range []struct {
		name, own string
		key       bool
	}{
		{"a variable with the key", "bearer_token_env_var = \"NOTION_KEY\"\n", true},
		{"a variable for the header", "env_http_headers = { \"Authorization\" = \"NOTION_KEY\" }\n", true},
		{"in other letters", "env_http_headers = { \"authorization\" = \"NOTION_KEY\" }\n", true},
		{"a program that gives the headers", "http_headers_helper = \"/usr/local/bin/notion-key\"\n", true},
		{"the header in other letters", "http_headers = { \"authorization\" = \"Bearer own\" }\n", true},
		{"the same header", "http_headers = { \"Authorization\" = \"Bearer own\" }\n", false}, // that of MCPScope replaces it
		{"another header", "env_http_headers = { \"X-Team\" = \"TEAM\" }\nhttp_headers = { \"X-Team\" = \"web\" }\n", false},
		{"no key", "", false},
	} {
		for state, off := range map[string]string{"on": "", "off": "enabled = false\n"} {
			name := tc.name + ", " + state
			r := newSharedRepo(t)
			r.withServers()
			r.render(Options{})
			r.ownCodex(entry + off + tc.own)
			own := codexServers(r.opts.forAllWork("codex"))
			var keys, left []string
			if tc.key {
				keys = []string{"notion"}
			} else if off != "" {
				left = []string{"notion"}
			}
			if got := own.WithOwnKey(r.m, "web-app", r.dir); len(got)+len(keys) > 0 && !reflect.DeepEqual(got, keys) {
				t.Errorf("%s: an own key for %v, want %v", name, got, keys)
			}
			if got := own.LeftOut(r.m, "web-app", r.dir); len(got)+len(left) > 0 && !reflect.DeepEqual(got, left) {
				t.Errorf("%s: left out %v, want %v", name, got, left)
			}
			r.render(Options{})
			if got := strings.Contains(r.read(codexFile), "enabled = true"); got != (len(left) > 0) {
				t.Errorf("%s: MCPScope turns it on: %v", name, got)
			}
			r.settled(name)
		}
	}
}

// A key only counts where MCPScope gives the server to Codex.
func TestAnOwnKeyWithoutUse(t *testing.T) {
	r := newSharedRepo(t)
	r.withServers()
	r.ownCodex("[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\nbearer_token_env_var = \"NOTION_KEY\"\n")
	keys := func() []string { return codexServers(r.opts.forAllWork("codex")).WithOwnKey(r.m, "web-app", r.dir) }
	if got := keys(); len(got) != 0 {
		t.Errorf("there is no file in the folder yet: %v", got)
	}
	r.render(Options{})
	r.m = r.turn("notion", manifest.ServerToggle{})
	if got := keys(); len(got) != 0 {
		t.Errorf("notion is off here: %v", got)
	}
	r.m = r.turn("notion", manifest.ServerToggle{Enabled: true})
	r.ownCodex("[mcp_servers.notion]\ncommand = \"notion\"\nenv = { \"NOTION_KEY\" = \"own\" }\n")
	if got := keys(); len(got) != 0 {
		t.Errorf("this one stops Codex: %v", got)
	}
}
