package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

const (
	recordTools = `"result":{"tools":[{"name":"get_record","description":"id up to 9007199254740993","inputSchema":{"properties":{"id":{"maximum":9007199254740993}}},"annotations":{"readOnlyHint":true}}]}`
	recordReply = `"result":{"content":[],"structuredContent":{"asked":%s,"size":18446744073709551615.10}}`
)

// recordServer is a remote server that answers get_record with the text of the arguments.
func recordServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(wantsSignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		var params struct{ Arguments json.RawMessage }
		_ = json.Unmarshal(req.Params, &params)
		switch {
		case r.Method != http.MethodPost:
			w.WriteHeader(http.StatusMethodNotAllowed)
		case len(req.ID) == 0:
			w.WriteHeader(http.StatusAccepted)
		case req.Method == "initialize":
			rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)(w, req.ID)
		case req.Method == "tools/list":
			rpcAnswer(recordTools)(w, req.ID)
		default:
			rpcAnswer(recordReply, params.Arguments)(w, req.ID)
		}
	})))
	t.Cleanup(srv.Close)
	return srv.URL
}

// localRecords is recordServer as a command.
var localRecords = manifest.ServerConfig{Transport: "stdio", Command: "sh", StdioMode: "daemon_managed", AllowDaemonStdio: true, CacheMode: "read_only", Args: []string{"-c", `
i=0
while [ "$i" -lt 40 ] && read -r line; do
  i=$((i+1))
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/initialized*) continue;;
    *tools/list*) reply='` + recordTools + `';;
    *tools/call*)
      asked=${line#*\"arguments\":}
      reply="\"result\":{\"content\":[],\"structuredContent\":{\"asked\":${asked%%\}*}},\"size\":18446744073709551615.10}}";;
    *) reply='"result":{}';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$reply"
done
`}}

// A number in JSON has no limit, but a float64 rounds it from 2^53 on, and Go reads each half of a
// character as the same one. Then two requests look the same, and an agent gets the record that
// somebody else asked for. A number also goes through as it is, both ways.
func TestEachRequestGetsItsOwnRecord(t *testing.T) {
	remote := recordServer(t)
	cached := manifest.ServerConfig{Transport: "http", URL: remote, CacheMode: "read_only"}
	m := webApp(map[string]manifest.ServerConfig{"notion": cached, "figma": cached, "postgres-local": localRecords})
	repo := m.Repos["web-app"]
	repo.Path = t.TempDir()
	repo.Servers["figma"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	m.Repos["web-app"] = repo
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	signInto(t, d, client, "notion", remote)
	signInto(t, d, client, "figma", remote)

	ask := func(path, id, method, params string) (reply, cached string) {
		t.Helper()
		resp, err := postMCP(d.ListenURL()+path, d.ownToken(), strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":%q,"params":%s}`, id, method, params)))
		noErr(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		noErr(t, err)
		return string(raw), resp.Header.Get("X-MCPScope-Cache")
	}
	for _, way := range []struct{ name, path, list, tools, call string }{
		{"remote", "/mcp/r/web-app/s/notion", "tools/list", `{}`, `{"name":"get_record","arguments":%s}`},
		{"local", "/mcp/r/web-app/s/postgres-local", "tools/list", `{}`, `{"name":"get_record","arguments":%s}`},
		{"gateway", "/mcp/r/web-app/gateway", "tools/call", `{"name":"mcpscope_search_tools","arguments":{"server":"figma"}}`, `{"name":"mcpscope_call_tool","arguments":{"server":"figma","tool":"get_record","arguments":%s}}`},
	} {
		t.Run(way.name, func(t *testing.T) {
			if tools, _ := ask(way.path, "9007199254740993", way.list, way.tools); !strings.Contains(tools, `"maximum":9007199254740993`) || !strings.Contains(tools, `"id":9007199254740993,`) {
				t.Errorf("the tools: %s", tools)
			}
			for _, args := range []string{
				`{"id":9007199254740992}`, `{"id":9007199254740993}`, `{"id":-9007199254740993}`, `{"id":18446744073709551615}`, `{"id":18446744073709551616}`,
				`{"id":0.1}`, `{"id":0.10000000000000000001}`, `{"id":1e400}`, `{"id":1e401}`, `{"id":[1,9007199254740993]}`, `{"id":"\ud800"}`, `{"id":"\ud801"}`,
			} {
				params := fmt.Sprintf(way.call, args)
				for _, want := range []string{"MISS", "HIT"} {
					reply, cached := ask(way.path, "1", "tools/call", params)
					if !strings.Contains(reply, `"asked":`+args+`,"size":18446744073709551615.10}`) || cached != want {
						t.Errorf("%s: %s, want %s: %s", args, cached, want, reply)
					}
				}
			}
		})
	}
}

// Agents write the same request in different ways, and share one answer.
func TestSameRequestsHaveOneKey(t *testing.T) {
	for want, others := range map[string][]string{
		`{}`:                          {``, ` null `, `{}`, `{"cursor":null}`, "{ \"cursor\" : null,\n\"_meta\":null }", `{"_meta":{"progressToken":7}}`},
		`{"_meta":{"workspace":"a"}}`: {`{"_meta":{"workspace":"a","progressToken":7}}`},
		`{"arguments":{"a":1,"b":["\u003cé\u003e",null]},"name":"search"}`: {`{"name":"search","arguments":{"b":["<é>",null],"a":1}}`, `{"arguments": {"a":1, "b":["\u003c\u00e9>", null]}, "_meta":null, "name":"search"}`},
	} {
		for _, params := range others {
			if got := string(canonicalJSON(json.RawMessage(params))); got != want {
				t.Errorf("%s:\n got %s\nwant %s", params, got, want)
			}
		}
	}
}

// Agents add per-call metadata (such as turn or tool-use IDs) in _meta on every tool call.
// The read-only tool cache must ignore _meta in its key while still forwarding _meta to the server.
func TestReadOnlyToolCacheIgnoresCallMeta(t *testing.T) {
	var (
		calls    int
		seenMeta []string
	)
	srv := httptest.NewServer(wantsSignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch {
		case r.Method != http.MethodPost:
			w.WriteHeader(http.StatusMethodNotAllowed)
		case len(req.ID) == 0:
			w.WriteHeader(http.StatusAccepted)
		case req.Method == "initialize":
			rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)(w, req.ID)
		case req.Method == "tools/list":
			rpcAnswer(recordTools)(w, req.ID)
		default:
			calls++
			var params struct {
				Arguments json.RawMessage
				Meta      json.RawMessage `json:"_meta"`
			}
			_ = json.Unmarshal(req.Params, &params)
			seenMeta = append(seenMeta, string(params.Meta))
			rpcAnswer(recordReply, params.Arguments)(w, req.ID)
		}
	})))
	t.Cleanup(srv.Close)

	m := webApp(map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: srv.URL, CacheMode: "read_only"}})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	signInto(t, d, client, "notion", srv.URL)

	ask := func(params string) (string, string) {
		t.Helper()
		resp, err := postMCP(d.ListenURL()+"/mcp/r/web-app/s/notion", d.ownToken(),
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+params+`}`))
		noErr(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		noErr(t, err)
		return string(raw), resp.Header.Get("X-MCPScope-Cache")
	}
	if got := asAgent(t, d, "notion", "tools/list", "{}"); !strings.Contains(got, `"get_record"`) {
		t.Fatalf("tools: %s", got)
	}

	metas := []string{
		`{"claudecode/toolUseId":"toolu_1","progressToken":1}`,
		`{"claudecode/toolUseId":"toolu_2","progressToken":2}`,
		`{"x-codex-turn-metadata":{"turn_id":"t1"},"conversation_id":"c1"}`,
	}
	for i, meta := range metas {
		want := "HIT"
		if i == 0 {
			want = "MISS"
		}
		reply, status := ask(`{"name":"get_record","arguments":{"id":9007199254740993},"_meta":` + meta + `}`)
		if status != want || !strings.Contains(reply, `"id":9007199254740993`) {
			t.Errorf("call %d (%s): status=%s want=%s reply=%s", i, meta, status, want, reply)
		}
	}
	if calls != 1 {
		t.Errorf("server received %d calls for identical read-only requests with different _meta, want 1", calls)
	}
	if len(seenMeta) != 1 || !strings.Contains(seenMeta[0], `"toolu_1"`) {
		t.Errorf("server did not receive forwarded _meta on first call: %q", seenMeta)
	}
	// Distinct arguments with lone surrogates must still stay separate even when _meta is stripped.
	for _, arg := range []string{`{"id":"\ud800"}`, `{"id":"\ud801"}`} {
		_, status := ask(`{"name":"get_record","arguments":` + arg + `,"_meta":{"claudecode/toolUseId":"toolu_3"}}`)
		if status != "MISS" {
			t.Errorf("distinct argument %s collided: %s", arg, status)
		}
	}
}
