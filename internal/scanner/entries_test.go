package scanner

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Agents read all of these files. A search line by line took a server for a part of the one above, gave
// it the address of the next one, or showed the values of env as arguments.
func TestScanReadsWhatAgentsRead(t *testing.T) {
	const linear = "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n"
	const linearRow = "linear http https://mcp.linear.app/mcp []"
	for name, tc := range map[string]struct {
		file, body, mistake string
		want                []string
	}{
		"a text in place of a list": {".codex/config.toml", "[mcp_servers.notion]\ncommand = \"npx\"\nargs = \"notion-mcp\"\nenv = { NOTION_KEY = \"hunter2horse\" }\nenabled = false\n\n" + linear, "",
			[]string{linearRow, "notion stdio npx [] off, with a key"}},
		"a list that does not end": {".codex/config.toml", "[mcp_servers.notion]\ncommand = \"npx\"\nargs = [\"-y\", \"notion-mcp\"\nenv = { NOTION_KEY = \"hunter2horse\" }\n\n" + linear,
			"line 3: the list of args has no ] at its end, or a value in it needs quotes", nil},
		"comments": {".codex/config.toml", "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"  # for the web team\n[mcp_servers.sentry]  # not now\nurl = 'https://mcp.sentry.dev/mcp'\nenabled = false  # not now\n" + linear, "",
			[]string{linearRow, "notion http https://mcp.notion.com/mcp []", "sentry http https://mcp.sentry.dev/mcp [] off"}},
		"names with quotes and dots": {".codex/config.toml", "[ mcp_servers . \"notion.work\" ]\nurl = \"https://mcp.notion.com/mcp\"\n[mcp_servers]\nlinear.url = \"https://mcp.linear.app/mcp\"\n", "",
			[]string{linearRow, "notion.work http https://mcp.notion.com/mcp []"}},
		"the keys of Codex": {".codex/config.toml", "[mcp_servers.figma]\nurl = \"https://mcp.figma.com/mcp\"\nbearer_token_env_var = \"FIGMA_TOKEN\"\n" +
			"[mcp_servers.github]\nurl = \"https://github.example.com/mcp\"\nenv_http_headers = { X-Key = \"GITHUB_KEY\" }\n" +
			"[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\nbearer_token = \"hunter2horse\"\n" +
			"[mcp_servers.sentry]\nurl = \"https://mcp.sentry.dev/mcp\"\n[mcp_servers.sentry.http_headers]\nAuthorization = \"Bearer hunter2horse\"\n", "",
			[]string{"figma http https://mcp.figma.com/mcp [] from elsewhere", "github http https://github.example.com/mcp [] from elsewhere",
				"notion http https://mcp.notion.com/mcp [] with a key", "sentry http https://mcp.sentry.dev/mcp [] with a key"}},
		"the keys of Claude Code": {".mcp.json", `{"mcpServers":{
			"figma":{"type":"http","url":"https://mcp.figma.com/mcp","headers":{"Authorization":"Bearer ${FIGMA_TOKEN}"}},
			"github":{"type":"http","url":"https://github.example.com/mcp","headersHelper":"/opt/bin/get-headers.sh"},
			"sentry":{"command":"npx","args":["sentry-mcp","--token","${SENTRY_TOKEN}"],"env":{"SENTRY_KEY":"hunter2horse"}}}}`, "",
			[]string{"figma http https://mcp.figma.com/mcp [] from elsewhere", "github http https://github.example.com/mcp [] from elsewhere",
				"sentry stdio npx [sentry-mcp --token ${SENTRY_TOKEN}] with a key from elsewhere"}},
		"comments of VS Code":   {".vscode/mcp.json", "{ // mine\n\"servers\": {\"playwright\": {\"command\": \"playwright-mcp\"},}}", "", []string{"playwright stdio playwright-mcp []"}},
		"a comment in the JSON": {".mcp.json", "{\n// mine\n\"mcpServers\": {}}", "line 2: a comment is not allowed in this file", nil},
		"a list of servers":     {".mcp.json", `{"mcpServers":["notion"]}`, "mcpServers must be a group", nil},
		"null":                  {".mcp.json", "null", "the file must start with {", nil},
		"an empty file":         {".mcp.json", "\n", "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			root := realTempDir(t)
			mustMkdir(t, filepath.Dir(filepath.Join(root, tc.file)))
			mustWrite(t, filepath.Join(root, tc.file), tc.body)
			text, configs := scanJSON(t, root)
			if strings.Contains(text, "hunter2horse") {
				t.Errorf("the report shows the secret: %s", text)
			}
			got := configs[tc.file]
			servers, ok := got["servers"].([]any)
			if mistake, _ := got["parse_error"].(string); mistake != tc.mistake || !ok {
				t.Fatalf("the mistake is %q, want %q: %v", mistake, tc.mistake, got)
			}
			var rows []string
			for _, s := range servers {
				s := s.(map[string]any)
				row := fmt.Sprint(s["name"], " ", s["transport"], " ")
				if address, ok := s["url"]; ok {
					row += fmt.Sprint(address, " []")
				} else if args, ok := s["args"].([]any); ok {
					row += fmt.Sprint(s["command"], " ", args)
				} else {
					row += fmt.Sprint(s["command"], " []")
				}
				var notes []string
				if s["disabled"] == true {
					notes = append(notes, " off")
				}
				if s["has_inline_secrets"] == true {
					notes = append(notes, " with a key")
				}
				if row += strings.Join(notes, ","); s["has_secret_refs"] == true {
					row += " from elsewhere"
				}
				rows = append(rows, row)
			}
			if !reflect.DeepEqual(rows, tc.want) {
				t.Errorf("got %q, want %q", rows, tc.want)
			}
		})
	}
}

// A file or a folder that nobody may read is no reason to stop, and the report names it.
func TestScanNamesWhatItMayNotRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	t.Setenv("HOME", t.TempDir())
	root := realTempDir(t)
	mustWrite(t, filepath.Join(root, ".mcp.json"), `{"mcpServers":{}}`)
	closed := filepath.Join(root, "api-server")
	mustMkdir(t, closed)
	for path, mode := range map[string]os.FileMode{filepath.Join(root, ".mcp.json"): 0, closed: 0} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	text, configs := scanJSON(t, root)
	if configs[".mcp.json"]["parse_error"] != "your user may not read it" || !strings.Contains(text, "api-server: your user may not read it.") {
		t.Errorf("%s", text)
	}
}

// MCPScope takes over the address and the access of a server. Everything else in an entry would go away
// without a word, for example a list of the tools that Codex may use.
func TestScanFindsTheSettingsThatOnlyTheAgentHas(t *testing.T) {
	entries, err := Entries("codex", []byte(`
[mcp_servers.linear]
url = "https://linear.example.com/mcp"
enabled = true
enabled_tools = ["search"]
tool_timeout_sec = 90
[mcp_servers.linear.tools.search]
approval_mode = "approve"
[mcp_servers.playwright]
command = "npx"
args = ["playwright-mcp"]
cwd = "/srv"
[mcp_servers.notion]
url = "http://127.0.0.1:8787/mcp/r/web-app/s/notion"
startup_timeout_sec = 20
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"linear": {"enabled_tools", "tool_timeout_sec", "tools"}, "playwright": {"cwd"}, "notion": nil}
	for _, s := range ExtractJSONServerMap(entries) {
		if !slices.Equal(s.Options, want[s.Name]) {
			t.Errorf("%s: %q", s.Name, s.Options)
		}
	}
}
