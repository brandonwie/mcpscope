package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// pagedServer is a remote server whose tool list comes in pages. A test changes them while the server
// runs. It does not know any other cursor.
type pagedServer struct {
	url    string
	mu     sync.Mutex
	pages  map[string]string                      // what stands in an answer, by cursor
	asked  []string                               // the cursors that somebody asked for
	during func(cursor string, req *http.Request) // runs before an answer
}

func startPages(t *testing.T, pages map[string]string) *pagedServer {
	t.Helper()
	s := &pagedServer{pages: pages}
	srv := httptest.NewServer(wantsSignIn(s))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *pagedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req rpcRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	switch {
	case r.Method != http.MethodPost:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	case len(req.ID) == 0:
		w.WriteHeader(http.StatusAccepted)
		return
	case req.Method != "tools/list":
		rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)(w, req.ID)
		return
	}
	var params struct{ Cursor json.RawMessage }
	_ = json.Unmarshal(req.Params, &params)
	cursor := strings.Trim(string(params.Cursor), `"`)
	s.mu.Lock()
	s.asked = append(s.asked, "<"+cursor+">")
	during := s.during
	s.mu.Unlock()
	if during != nil {
		during(cursor, r)
	}
	s.mu.Lock()
	page, ok := s.pages[cursor]
	s.mu.Unlock()
	if !ok {
		page = `"error":{"code":-32602,"message":"unknown cursor"}`
	}
	rpcAnswer("%s", page)(w, req.ID)
}

// startPagesWithoutEnd starts a server that always names one more page.
func startPagesWithoutEnd(t *testing.T) *pagedServer {
	t.Helper()
	up := startPages(t, nil)
	up.during = func(cursor string, _ *http.Request) {
		n, _ := strconv.Atoi(cursor)
		up.set(map[string]string{cursor: page(strconv.Itoa(n+1), fmt.Sprintf("get_page_%d", n+1))})
	}
	return up
}

func (s *pagedServer) set(pages map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages = pages
}

// news returns the cursors that somebody asked for since the last call.
func (s *pagedServer) news() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked := strings.Join(s.asked, "")
	s.asked = nil
	return asked
}

// page is an answer with these tools. The ones that begin with "get" only read. next is the JSON of
// the cursor.
func page(next string, tools ...string) string {
	list := make([]string, len(tools))
	for i, name := range tools {
		list[i] = fmt.Sprintf(`{"name":%q,"annotations":{"readOnlyHint":%t}}`, name, strings.HasPrefix(name, "get"))
	}
	if next != "" {
		next = `,"nextCursor":` + next
	}
	return fmt.Sprintf(`"result":{"tools":[%s]%s}`, strings.Join(list, ","), next)
}

func threePages() map[string]string {
	return map[string]string{"": page(`"a"`, "get_page", "add_page"), "a": page(`"b"`, "get_user"), "b": page("", "drop_page")}
}

// The status counts the tools of a whole list, however many pages an agent has to read for it. The
// numbers move once for a new list, and not with each page.
func TestStatusCountsAllPagesOfAList(t *testing.T) {
	up := startPages(t, nil)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.url)}))
	signInto(t, d, client, "notion", up.url)
	log := readEvents(t, d)
	log.next("hello")
	changed := func() { d.upstreamChanged("notion") }
	pause := func() {
		noErr(t, client.DisableServer(t.Context(), "notion"))
		noErr(t, client.EnableServer(t.Context(), "notion"))
	}
	const failure = `"error":{"code":-32603,"message":"out of order"}`
	for _, step := range []struct {
		name         string
		pages        map[string]string // what the server has from now on
		before       func()
		cursor       string // the page that an agent asks for
		tools, reads int
		news         bool // the status has something new
	}{
		{"the first page of the first list", threePages(), nil, "", 2, 1, true},
		{"the second page", nil, nil, "a", 3, 2, true},
		{"the last page", nil, nil, "b", 4, 2, true},
		{"the last page once more", nil, nil, "b", 4, 2, false},
		{"the same list again", nil, nil, "", 4, 2, false},
		{"its second page", nil, nil, "a", 4, 2, false},
		{"its second page once more", nil, nil, "a", 4, 2, false},
		{"its last page", nil, nil, "b", 4, 2, false},
		{"another list begins", map[string]string{"": page(`"c"`, "get_page"), "c": page("", "add_page")}, nil, "", 4, 2, false},
		{"and ends", nil, nil, "c", 2, 1, true},
		{"a tool is gone, and one page is enough", map[string]string{"": page("", "get_page")}, nil, "", 1, 1, true},
		{"three pages again", threePages(), nil, "", 1, 1, false},
		{"the list changed before the second page", nil, changed, "a", 1, 1, false},
		{"and the agent reads on", nil, nil, "b", 1, 1, false},
		{"then it begins again", nil, nil, "", 1, 1, false},
		{"its second page after a change", nil, nil, "a", 1, 1, false},
		{"its last page after a change", nil, nil, "b", 4, 2, true},
		{"a later page fails", map[string]string{"": page(`"a"`, "get_page", "add_page"), "a": failure}, nil, "a", 4, 2, true},
		{"its first page works", nil, nil, "", 4, 2, true},
		{"the server forgot the cursor", nil, nil, "b", 4, 2, false},
		{"no list at all", map[string]string{"": failure}, nil, "", 0, 0, true},
		{"a part is more than nothing", threePages(), nil, "", 2, 1, true},
		{"somebody pauses the server for a moment", nil, pause, "a", 0, 0, true},
		{"and the agent reads on after the pause", nil, nil, "b", 0, 0, false},
		{"until it begins again", nil, nil, "", 2, 1, true},
	} {
		if step.pages != nil {
			up.set(step.pages)
		}
		if step.before != nil {
			step.before()
		}
		params := "{}"
		if step.cursor != "" {
			params = fmt.Sprintf(`{"cursor":%q}`, step.cursor)
		}
		asAgent(t, d, "notion", "tools/list", params)
		got, s := log.catchUp(client), serverStatus(t, client, "notion")
		if s.ToolCount != step.tools || s.ReadOnlyToolCount != step.reads || (got != "") != step.news {
			t.Errorf("%s: %d tools, %d only read, news %q, want %d, %d, %t", step.name, s.ToolCount, s.ReadOnlyToolCount, got, step.tools, step.reads, step.news)
		}
	}
}

// A tool that writes now must not have its answers kept, also while the rest of the list is missing.
func TestToolThatWritesNowCountsAtOnce(t *testing.T) {
	up := startPages(t, map[string]string{"": page(`"a"`, "get_page"), "a": page("", "get_user")})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.url)}))
	signInto(t, d, client, "notion", up.url)
	asAgent(t, d, "notion", "tools/list", `{}`)
	asAgent(t, d, "notion", "tools/list", `{"cursor":"a"}`)
	up.set(map[string]string{"": strings.Replace(page(`"b"`, "get_page"), "true", "false", 1), "b": page("", "get_user")})
	asAgent(t, d, "notion", "tools/list", `{}`)
	if s := serverStatus(t, client, "notion"); s.ToolCount != 2 || s.ReadOnlyToolCount != 1 {
		t.Fatalf("%+v", s)
	}
	if st := d.states["notion"]; st.readOnlyTools["get_page"] || !st.readOnlyTools["get_user"] {
		t.Fatalf("tools that only read: %v", st.readOnlyTools)
	}
}

// The process of a local server has its own list, and its own way to say that the list changed.
func TestLocalServerWithPages(t *testing.T) {
	m := webApp(map[string]manifest.ServerConfig{"postgres-local": {Transport: "stdio", Command: "sh", StdioMode: "daemon_managed", AllowDaemonStdio: true, Args: []string{"-c", `
i=0
while [ "$i" -lt 40 ] && read -r line; do
  i=$((i+1))
  id=${line#*\"id\":}
  id=${id%%,*}
  reply='"result":{"content":[]}'
  case "$line" in
    *notifications/initialized*) continue;;
    *cursor*) reply='` + page("", "get_rows") + `';;
    *tools/list*) reply='` + page(`"a"`, "get_table", "drop_table") + `';;
    *migrate*) echo '{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$reply"
done
`}}})
	repo := m.Repos["web-app"]
	repo.Path = t.TempDir()
	m.Repos["web-app"] = repo
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	const first, second = `{}`, `{"cursor":"a"}`
	for _, step := range []struct {
		name, method, params string
		tools, reads         int
	}{
		{"the first page", "tools/list", first, 2, 1},
		{"the second page", "tools/list", second, 3, 2},
		{"the first page again", "tools/list", first, 3, 2},
		{"another list, which nobody read yet", "tools/call", `{"name":"migrate"}`, 3, 0},
		{"the rest of the old list", "tools/list", second, 3, 0},
		{"the new list begins", "tools/list", first, 3, 0},
		{"the new list ends", "tools/list", second, 3, 2},
	} {
		asAgent(t, d, "postgres-local", step.method, step.params)
		if s := serverStatus(t, client, "postgres-local"); s.ToolCount != step.tools || s.ReadOnlyToolCount != step.reads {
			t.Errorf("%s: %d tools, %d only read, want %d, %d", step.name, s.ToolCount, s.ReadOnlyToolCount, step.tools, step.reads)
		}
	}
}

// search asks the gateway of web-app for the tools of figma and returns their names, and the rest of
// the answer that a person reads.
func search(t *testing.T, d *Daemon, query string) (names, words string) {
	t.Helper()
	resp, err := postMCP(d.ListenURL()+"/mcp/r/web-app/gateway", d.localToken, strings.NewReader(fmt.Sprintf(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mcpscope_search_tools","arguments":{"server":"figma","query":%q,"limit":50}}}`, query)))
	noErr(t, err)
	defer resp.Body.Close()
	var reply struct {
		Result struct {
			IsError           bool
			Content           []struct{ Text string }
			StructuredContent struct {
				Tools         []struct{ Name string }
				SkippedErrors map[string]string `json:"skipped_errors"`
			}
		}
	}
	noErr(t, json.NewDecoder(resp.Body).Decode(&reply))
	var list []string
	for _, tool := range reply.Result.StructuredContent.Tools {
		list = append(list, tool.Name)
	}
	words = reply.Result.StructuredContent.SkippedErrors["figma"]
	if reply.Result.IsError {
		words = reply.Result.Content[0].Text
	}
	return strings.Join(list, " "), words
}

func startGateway(t *testing.T, up *pagedServer, limit time.Duration) (*Daemon, *broker.Client) {
	t.Helper()
	m := webApp(map[string]manifest.ServerConfig{"figma": remoteServer(up.url)})
	m.Repos["web-app"].Servers["figma"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	d.proxy.listLimit = limit
	client := start(t, d)
	signInto(t, d, client, "figma", up.url)
	return d, client
}

// An agent behind the gateway sees no pages. A tool on the second one must not be missing.
func TestGatewayReadsAllPages(t *testing.T) {
	const all = "get_page add_page get_user drop_page"
	for name, tc := range map[string]struct {
		pages       map[string]string
		want, asked string
	}{
		"three pages":              {threePages(), all, "<><a><b>"},
		"an empty page":            {map[string]string{"": page(`"a"`, "get_page"), "a": page(`"b"`), "b": page("", "add_page")}, "get_page add_page", "<><a><b>"},
		"no cursor in other words": {map[string]string{"": page(`"a"`, "get_page"), "a": page(`""`, "add_page")}, "get_page add_page", "<><a>"},
		"null":                     {map[string]string{"": page(`null`, "get_page")}, "get_page", "<>"},
		"a number that is long":    {map[string]string{"": page(`9007199254740993`, "get_page"), "9007199254740993": page("", "add_page")}, "get_page add_page", "<><9007199254740993>"},
		"a page that names itself": {map[string]string{"": page(`"a"`, "get_page"), "a": page(`"a"`, "add_page")}, "get_page add_page", "<><a>"},
		"round in circles":         {map[string]string{"": page(`"a"`, "get_page"), "a": page(`"b"`, "add_page"), "b": page(`"a"`, "get_page", "get_user")}, "get_page add_page get_user", "<><a><b>"},
	} {
		t.Run(name, func(t *testing.T) {
			up := startPages(t, tc.pages)
			d, client := startGateway(t, up, 0)
			if got, words := search(t, d, ""); got != tc.want || words != "" {
				t.Errorf("got %s %s, want %s", got, words, tc.want)
			}
			if s := serverStatus(t, client, "figma"); s.ToolCount != len(strings.Fields(tc.want)) || s.LastError != "" {
				t.Errorf("status %+v", s)
			}
			if asked := up.news(); asked != tc.asked {
				t.Errorf("asked for %s, want %s", asked, tc.asked)
			}
			if got, _ := search(t, d, ""); got != tc.want || up.news() != "" {
				t.Errorf("the next search does not use the cache: %s", got)
			}
		})
	}
}

// What can happen while the gateway reads page after page.
func TestGatewayListIsInterrupted(t *testing.T) {
	const refused = `"error":{"code":-32603,"message":"out of order"}`
	t.Run("a later page fails", func(t *testing.T) {
		up := startPages(t, map[string]string{"": page(`"a"`, "get_page"), "a": refused})
		d, client := startGateway(t, up, 0)
		if got, words := search(t, d, ""); got != "get_page" || !strings.Contains(words, "out of order") {
			t.Errorf("got %q %q", got, words)
		}
		if s := serverStatus(t, client, "figma"); s.ToolCount != 1 || !strings.Contains(s.LastError, "out of order") {
			t.Errorf("status %+v", s)
		}
		// The first page is still in the cache, and the server does not know its cursor any more.
		up.news()
		up.set(map[string]string{"": page(`"c"`, "get_page"), "c": page("", "add_page")})
		if got, words := search(t, d, "add"); got != "add_page" || words != "" {
			t.Errorf("after the repair: %q %q", got, words)
		}
		if s := serverStatus(t, client, "figma"); s.ToolCount != 2 || s.LastError != "" {
			t.Errorf("status after the repair %+v", s)
		}
	})
	t.Run("the first page fails", func(t *testing.T) {
		d, _ := startGateway(t, startPages(t, map[string]string{"": refused}), 0)
		if got, words := search(t, d, ""); got != "" || !strings.HasPrefix(words, "MCPScope: ") || !strings.Contains(words, "out of order") {
			t.Errorf("got %q %q", got, words)
		}
	})
	t.Run("the list changes", func(t *testing.T) {
		up := startPages(t, threePages())
		d, client := startGateway(t, up, 0)
		var once sync.Once
		up.during = func(cursor string, _ *http.Request) {
			if cursor == "a" {
				once.Do(func() {
					up.set(map[string]string{"": page(`"a"`, "add_page"), "a": page("", "get_user", "new_page")})
					d.upstreamChanged("figma")
				})
			}
		}
		if got, words := search(t, d, ""); got != "add_page get_user new_page" || words != "" {
			t.Errorf("got %q %q", got, words)
		}
		if asked, s := up.news(), serverStatus(t, client, "figma"); asked != "<><a><><a>" || s.ToolCount != 3 {
			t.Errorf("asked for %s, status %+v", asked, s)
		}
	})
	t.Run("the list has no end", func(t *testing.T) {
		up := startPagesWithoutEnd(t)
		d, client := startGateway(t, up, 0)
		last := fmt.Sprintf("get_page_%d", maxToolPages)
		if got, words := search(t, d, last); got != last || words != "figma has more than 100 pages of tools, so some are missing" {
			t.Errorf("got %q %q", got, words)
		}
		if n, s := strings.Count(up.news(), "<"), serverStatus(t, client, "figma"); n != maxToolPages || s.ToolCount != maxToolPages || s.LastError != "" {
			t.Errorf("%d pages, status %+v", n, s)
		}
	})
	t.Run("a page does not come", func(t *testing.T) {
		up := startPages(t, threePages())
		d, client := startGateway(t, up, time.Second) // for all pages together
		up.during = func(cursor string, req *http.Request) {
			if cursor == "a" {
				<-req.Context().Done()
			}
		}
		if got, words := search(t, d, ""); got != "get_page add_page" || !strings.Contains(words, "did not answer in time") {
			t.Errorf("got %q %q", got, words)
		}
		if s := serverStatus(t, client, "figma"); s.ToolCount != 2 || s.LastError != "context deadline exceeded" {
			t.Errorf("status %+v", s)
		}
	})
	t.Run("somebody turns the server off", func(t *testing.T) {
		up := startPages(t, threePages())
		d, client := startGateway(t, up, 0)
		up.during = func(cursor string, _ *http.Request) {
			if cursor == "a" {
				if err := changeWebApp(d, client, func(repo *manifest.RepoConfig) {
					repo.Servers["figma"] = manifest.ServerToggle{Exposure: "gateway"}
				}); err != nil {
					t.Error(err)
				}
			}
		}
		if got, words := search(t, d, ""); got != "" || !strings.Contains(words, "figma is off in web-app") {
			t.Errorf("got %q %q", got, words)
		}
		if s := serverStatus(t, client, "figma"); s.LastError != "" {
			t.Errorf("status %+v", s)
		}
	})
}

// The first page can stay in the cache for longer than the server knows its cursor. An agent that
// begins again must then get a new first page.
func TestForgottenCursorLeavesTheCache(t *testing.T) {
	up := startPages(t, threePages())
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.url)}))
	signInto(t, d, client, "notion", up.url)
	list := func(params string) string { return post(t, d, "/mcp/r/web-app/s/notion", "tools/list", params) }
	for range 2 {
		if text := list(`{}`); text != "" {
			t.Fatal(text)
		}
	}
	up.set(map[string]string{"": page(`"c"`, "get_page"), "c": page("", "add_page")})
	if text := list(`{"cursor":"a"}`); text != "unknown cursor" {
		t.Fatalf("the server knows the old cursor: %q", text)
	}
	list(`{}`)
	list(`{"cursor":"c"}`)
	if asked, s := up.news(), serverStatus(t, client, "notion"); asked != "<><a><><c>" || s.ToolCount != 2 {
		t.Fatalf("asked for %s, status %+v", asked, s)
	}
}

// The service counts the tools itself before the first agent does.
func TestCheckReadsAllPages(t *testing.T) {
	up := startPages(t, threePages())
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.url)}))
	signInto(t, d, client, "notion", up.url)
	d.warm("notion")
	if asked, s := up.news(), serverStatus(t, client, "notion"); asked != "<><a><b>" || s.ToolCount != 4 || s.ReadOnlyToolCount != 2 {
		t.Fatalf("asked for %s, status %+v", asked, s)
	}
}
