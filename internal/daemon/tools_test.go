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

func (s *pagedServer) react(during func(cursor string, req *http.Request)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.during = during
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
		{"its first page alone does not clear the error", nil, nil, "", 4, 2, false},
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
	st := d.states["notion"]
	u := upstream{st: st, account: d.account("notion", st.srv)}
	if st.readOnlyTools["get_page"] || !st.readOnlyTools["get_user"] || d.onlyReads(u, "get_page") || !d.onlyReads(u, "get_user") {
		t.Fatalf("tools that only read: %v and %v", st.readOnlyTools, d.proxy.lists[st].sure)
	}
	// Some servers have new names all the time, so the service forgets the old ones.
	up.set(map[string]string{"": page("", "get_team")})
	asAgent(t, d, "notion", "tools/list", `{}`)
	if known := d.proxy.lists[st]; len(known.reads) != 1 || len(known.sure) != 1 {
		t.Errorf("the service still knows %v and %v", known.reads, known.sure)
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

// The last page of this list always fails, so the problem stays while the first page is good.
func TestLocalServerThatFailsAtALaterPage(t *testing.T) {
	m := webApp(map[string]manifest.ServerConfig{"figma": {Transport: "stdio", Command: "sh", AllowDaemonStdio: true, Args: []string{"-c", `
i=0
while [ "$i" -lt 40 ] && read -r line; do
  i=$((i+1))
  id=${line#*\"id\":}
  id=${id%%,*}
  reply='"result":{}'
  case "$line" in
    *notifications/initialized*) continue;;
    *cursor*) reply='"error":{"code":-32000,"message":"no such table"}';;
    *tools/list*) reply='` + page(`"a"`, "get_table") + `';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$reply"
done
`}}})
	m.Repos["web-app"] = manifest.RepoConfig{Path: t.TempDir(), Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"figma": {Enabled: true, Exposure: "gateway"}}}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	log := readEvents(t, d)
	log.next("hello")
	for _, want := range []string{"servers", ""} {
		d.cache.Clear()
		if got, words := search(t, d, ""); got != "get_table" || !strings.Contains(words, "no such table") {
			t.Fatalf("got %q %q", got, words)
		}
		if topics, s := log.catchUp(client), serverStatus(t, client, "figma"); topics != want || !strings.Contains(s.LastError, "no such table") || s.ToolCount != 1 {
			t.Errorf("topics %q, want %q, status %+v", topics, want, s)
		}
	}
}

// foundTools is the answer to a search.
type foundTools struct {
	Tools         []struct{ Server, Name string }
	Matches       int
	More          string
	SkippedErrors map[string]string `json:"skipped_errors"`
}

// searchAll asks the gateway of web-app for tools. It returns their names, such as figma/get_page, and
// what a person reads about each server that did not give all of them.
func searchAll(t *testing.T, d *Daemon, arguments string) (names string, words map[string]string) {
	t.Helper()
	names, found := searchFor(t, d, arguments)
	return names, found.SkippedErrors
}

func searchFor(t *testing.T, d *Daemon, arguments string) (names string, found foundTools) {
	t.Helper()
	resp, err := postMCP(d.ListenURL()+"/mcp/r/web-app/gateway", d.ownToken(), strings.NewReader(fmt.Sprintf(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mcpscope_search_tools","arguments":%s}}`, arguments)))
	noErr(t, err)
	defer resp.Body.Close()
	var reply struct {
		Result struct {
			IsError           bool
			Content           []struct{ Text string }
			StructuredContent foundTools
		}
	}
	noErr(t, json.NewDecoder(resp.Body).Decode(&reply))
	if reply.Result.IsError {
		return "", foundTools{SkippedErrors: map[string]string{"figma": reply.Result.Content[0].Text}}
	}
	var list []string
	for _, tool := range reply.Result.StructuredContent.Tools {
		list = append(list, tool.Server+"/"+tool.Name)
	}
	return strings.Join(list, " "), reply.Result.StructuredContent
}

// search asks only for the tools of figma.
func search(t *testing.T, d *Daemon, query string) (names, words string) {
	t.Helper()
	names, all := searchAll(t, d, fmt.Sprintf(`{"server":"figma","query":%q,"limit":50}`, query))
	return strings.ReplaceAll(names, "figma/", ""), all["figma"]
}

func startGateway(t *testing.T, up *pagedServer, limit time.Duration) (*Daemon, *broker.Client) {
	t.Helper()
	return startGateways(t, map[string]*pagedServer{"figma": up}, func(d *Daemon) { d.proxy.listLimit = limit })
}

// startGateways puts these servers behind the gateway of web-app. prepare runs before the daemon starts.
func startGateways(t *testing.T, servers map[string]*pagedServer, prepare func(*Daemon)) (*Daemon, *broker.Client) {
	t.Helper()
	m := webApp(map[string]manifest.ServerConfig{})
	for name, up := range servers {
		m.Servers[name] = remoteServer(up.url)
		m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	}
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	prepare(d)
	client := start(t, d)
	for name, up := range servers {
		signInto(t, d, client, name, up.url)
	}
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

// manyTools are 50 tools and, behind them, the one that has only their common name.
func manyTools() map[string]string {
	names := make([]string, 50)
	for i := range names {
		names[i] = fmt.Sprintf("search_%02d", i)
	}
	return map[string]string{"": page(`"a"`, names...), "a": page("", "search")}
}

// Fifty tools with longer names hid the one that an agent asked for by its name, and nothing said that there are more.
func TestGatewaySaysWhenMoreToolsMatch(t *testing.T) {
	d, _ := startGateways(t, map[string]*pagedServer{"figma": startPages(t, manyTools()), "notion": startPages(t, threePages())}, func(*Daemon) {})
	for name, tc := range map[string]struct {
		arguments string
		first     string
		tools     int
		matches   int // or 0 when nobody can know it
		more      bool
	}{
		"the name of a tool":    {`{"server":"figma","query":"Search","limit":100}`, "figma/search", 50, 51, true},
		"all tools of a server": {`{"server":"figma"}`, "figma/search_00", 20, 51, true},
		"one tool":              {`{"server":"figma","query":"search_49","limit":1}`, "figma/search_49", 1, 1, false},
		"no tool":               {`{"server":"figma","query":"page"}`, "", 0, 0, false},
		"every server, and the first one fills the answer":  {`{"query":"search","limit":50}`, "figma/search", 50, 0, true},
		"every server, and nobody asked the last one":       {`{"query":"search_49","limit":1}`, "figma/search_49", 1, 0, true},
		"every server, and the last one just has all tools": {`{"query":"page","limit":3}`, "notion/get_page", 3, 0, false},
	} {
		names, found := searchFor(t, d, tc.arguments)
		first, _, _ := strings.Cut(names, " ")
		if first != tc.first || len(found.Tools) != tc.tools || found.Matches != tc.matches || (found.More != "") != tc.more {
			t.Errorf("%s: %d tools from %s on, %d match, %q", name, len(found.Tools), first, found.Matches, found.More)
		}
	}
}

// The gateway cannot start a task, so a tool that runs only as one is of no use there.
func TestGatewayLeavesOutWhatItCannotCall(t *testing.T) {
	d, client := startGateway(t, startPages(t, map[string]string{
		"": `"result":{"tools":[{"name":"build","execution":{"taskSupport":"required"}}],"nextCursor":"more"}`,
		"more": `"result":{"tools":[{"name":"look"},
		{"name":"export","execution":{"taskSupport":"required"}},{"name":"count","execution":{"taskSupport":"optional"}},{"name":"draw","execution":"soon"}]}`}), 0)
	for range 2 { // the second answer comes from the cache
		if names, found := searchFor(t, d, `{"server":"figma"}`); names != "figma/look figma/count figma/draw" || found.Matches != 3 {
			t.Errorf("got %s, %d match", names, found.Matches)
		}
		if s := serverStatus(t, client, "figma"); s.ToolCount != 3 || s.LastError != "" {
			t.Errorf("status: %d tools, error %q", s.ToolCount, s.LastError)
		}
	}
}

// verify said that a server works when the gateway had only a part of its tools, and it counted no more than 50.
func TestTheCheckOfTheGatewaySeesAllTools(t *testing.T) {
	check := func(pages map[string]string) *broker.MCPProbeResult {
		d, _ := startGateway(t, startPages(t, pages), 0)
		return broker.ProbeGatewayMCP(t.Context(), d.ListenURL()+"/mcp/r/web-app/gateway", d.ownToken(), "figma")
	}
	if got := check(manyTools()); got.Error != "" || got.UpstreamToolCount != 51 {
		t.Errorf("%d of 51 tools, %q", got.UpstreamToolCount, got.Error)
	}
	if got := check(map[string]string{"": page(`"a"`, "get_page")}); !strings.Contains(got.Error, "unknown cursor") {
		t.Errorf("only the first page came: %d tools, %q", got.UpstreamToolCount, got.Error)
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
	t.Run("the list changes, and its last page is in the cache", func(t *testing.T) {
		up := startPages(t, threePages())
		d, client := startGateway(t, up, 0)
		var once sync.Once
		up.react(func(cursor string, _ *http.Request) {
			if cursor == "a" {
				once.Do(func() { d.upstreamChanged("figma") })
			}
		})
		if got, words := search(t, d, ""); got != "get_page add_page get_user drop_page" || words != "" {
			t.Errorf("got %q %q", got, words)
		}
		if asked, s := up.news(), serverStatus(t, client, "figma"); asked != "<><a><b><><a>" || s.ToolCount != 4 || s.ReadOnlyToolCount != 2 {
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
		// The search does not wait until the request that it gave up is over.
		waitFor(t, "the error of the page", func() bool { return serverStatus(t, client, "figma").LastError == "context deadline exceeded" })
		if s := serverStatus(t, client, "figma"); s.ToolCount != 2 {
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
	// An unrelated answer cannot replace the missing tools.
	asAgent(t, d, "notion", "prompts/list", "{}")
	for _, params := range []string{`{}`, `{"cursor":"old"}`} {
		list(params)
		if s := serverStatus(t, client, "notion"); !strings.Contains(s.LastError, "incomplete tool list") {
			t.Errorf("the list is still incomplete: %q", s.LastError)
		}
	}
	list(`{"cursor":"c"}`)
	if asked, s := up.news(), serverStatus(t, client, "notion"); asked != "<><a><><old><c>" || s.ToolCount != 2 || s.LastError != "" {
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

// An agent hears of a change and begins again. By then, the last page can be in the cache, because the
// agent got it after the change.
func TestAgentReadsAChangedList(t *testing.T) {
	up := startPages(t, threePages())
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.url)}))
	signInto(t, d, client, "notion", up.url)
	var once sync.Once
	up.react(func(cursor string, _ *http.Request) {
		if cursor == "a" {
			once.Do(func() { d.upstreamChanged("notion") })
		}
	})
	for range 2 {
		for _, params := range []string{`{}`, `{"cursor":"a"}`, `{"cursor":"b"}`} {
			if text := post(t, d, "/mcp/r/web-app/s/notion", "tools/list", params); text != "" {
				t.Fatal(text)
			}
		}
	}
	if asked, s := up.news(), serverStatus(t, client, "notion"); asked != "<><a><b><><a>" || s.ToolCount != 4 || s.ReadOnlyToolCount != 2 {
		t.Errorf("asked for %s, status %+v", asked, s)
	}
}

// An agent asks for the first page while the service reads the last one. That takes nothing from the
// numbers of the service, but a tool that writes by then counts at once.
func TestAgentAsksWhileTheServiceReads(t *testing.T) {
	writes := threePages()
	writes[""] = strings.Replace(writes[""], "true", "false", 1)
	for name, tc := range map[string]struct {
		pages map[string]string // what the server has when the agent asks
		reads int
	}{
		"the same list":       {threePages(), 2},
		"get_page writes now": {writes, 1},
	} {
		t.Run(name, func(t *testing.T) {
			up := startPages(t, threePages())
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.url)}))
			signInto(t, d, client, "notion", up.url)
			up.react(func(cursor string, _ *http.Request) {
				if cursor == "b" {
					up.set(tc.pages)
					if _, err := agentAsks(t.Context(), d, "notion", "tools/list", `{}`); err != nil {
						t.Error(err)
					}
				}
			})
			d.warm("notion")
			if s := serverStatus(t, client, "notion"); s.ToolCount != 4 || s.ReadOnlyToolCount != tc.reads {
				t.Errorf("%d tools, %d only read, want 4, %d", s.ToolCount, s.ReadOnlyToolCount, tc.reads)
			}
		})
	}
}

// A list that comes from the cache says nothing about the server of now.
func TestListFromTheCacheIsNoNews(t *testing.T) {
	up := startPages(t, threePages())
	d, client := startGateway(t, up, 0)
	setPauses(d, time.Hour, time.Hour)
	all, _ := search(t, d, "")
	up.set(map[string]string{"": `"error":{"code":-32603,"message":"out of order"}`})
	d.warm("figma")
	up.news()
	if got, words := search(t, d, ""); got != all || words != "" || up.news() != "" {
		t.Errorf("the list from the cache: %q %q", got, words)
	}
	if s := serverStatus(t, client, "figma"); s.ToolCount != 0 || !strings.Contains(s.LastError, "out of order") || len(planned(d)) != 1 {
		t.Errorf("status %+v, plans %v", s, planned(d))
	}
}

// pageTimes notes until when each request for a page of a tool list can wait.
type pageTimes struct {
	next http.RoundTripper
	mu   sync.Mutex
	ends []time.Time
}

func (p *pageTimes) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.GetBody != nil {
		var rpc rpcRequest
		body, _ := req.GetBody()
		_ = json.NewDecoder(body).Decode(&rpc)
		if end, ok := req.Context().Deadline(); ok && rpc.Method == "tools/list" {
			p.mu.Lock()
			p.ends = append(p.ends, end)
			p.mu.Unlock()
		}
	}
	return p.next.RoundTrip(req)
}

// An agent waits for all pages of a list together. A check has nobody who waits, and a long list from a
// server that is well must not end as a server that does not answer.
func TestTimeForAList(t *testing.T) {
	for name, tc := range map[string]struct {
		read  func(*testing.T, *Daemon)
		limit time.Duration // for the whole list
		each  bool          // each page has its own time
		time  time.Duration // for the first page
	}{
		"behind the gateway":        {func(t *testing.T, d *Daemon) { search(t, d, "") }, 0, false, requestLimit},
		"in a check":                {func(_ *testing.T, d *Daemon) { d.warm("figma") }, 0, true, longestCheck},
		"after a sign-in":           {func(_ *testing.T, d *Daemon) { d.oauth.OnAuthReady("figma") }, 0, true, longestCheck},
		"in a check of a long list": {func(_ *testing.T, d *Daemon) { d.warm("figma") }, longestCheck / 2, false, longestCheck / 2},
	} {
		t.Run(name, func(t *testing.T) {
			var pages *pageTimes
			d, client := startGateways(t, map[string]*pagedServer{"figma": startPages(t, threePages())}, func(d *Daemon) {
				d.proxy.listLimit = tc.limit
				pages = &pageTimes{next: d.httpClient.Transport}
				d.httpClient.Transport = pages
			})
			started := time.Now()
			tc.read(t, d)
			took := time.Since(started)
			if s := serverStatus(t, client, "figma"); s.ToolCount != 4 || len(pages.ends) != 3 {
				t.Fatalf("%d pages, status %+v", len(pages.ends), s)
			}
			if has := pages.ends[0].Sub(started); has < tc.time || has > tc.time+took {
				t.Errorf("the first page has %s, want %s", has, tc.time)
			}
			for i, end := range pages.ends[1:] {
				if later := end.After(pages.ends[i]); later != tc.each {
					t.Errorf("page %d has its own time: %v, want %v", i+2, later, tc.each)
				}
			}
		})
	}
}

// A search without a server asks all of them at the same time. The order of the answer is still the
// order of the names.
func TestSearchAsksSideBySide(t *testing.T) {
	figma, linear := startPages(t, threePages()), startPages(t, map[string]string{"": page("", "get_issue", "add_issue")})
	d, _ := startGateways(t, map[string]*pagedServer{"figma": figma, "linear": linear}, func(*Daemon) {})
	asked := make(chan struct{})
	linear.react(func(string, *http.Request) { close(asked) })
	figma.react(func(cursor string, _ *http.Request) {
		if cursor == "b" {
			select {
			case <-asked:
			case <-time.After(20 * time.Second):
				t.Error("linear waits until figma is done")
			}
		}
	})
	const want = "figma/get_page figma/add_page figma/get_user figma/drop_page linear/get_issue"
	if got, words := searchAll(t, d, `{"limit":5}`); got != want || len(words) != 0 {
		t.Errorf("got %s %v, want %s", got, words, want)
	}
}

// Most agents give up after a minute. A server that takes long must not keep the tools of the others from
// them, and it did nothing wrong. Its answer is there for the next search. The process of playwright
// never answers.
func TestSearchDoesNotWaitForSlowServers(t *testing.T) {
	figma, linear := startPages(t, threePages()), startPages(t, map[string]string{"": page("", "get_issue")})
	late := make(chan struct{})
	answer := sync.OnceFunc(func() { close(late) })
	t.Cleanup(answer)
	d, client := startGateways(t, map[string]*pagedServer{"figma": figma, "linear": linear}, func(d *Daemon) {
		d.proxy.searchLimit = 2 * time.Second
		noErr(t, edit(d, func(m *manifest.Manifest) {
			m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "sleep", Args: []string{"60"}, AllowDaemonStdio: true}
			repo := m.Repos["web-app"]
			repo.Path = t.TempDir()
			repo.Servers["playwright"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
			m.Repos["web-app"] = repo
		}))
	})
	figma.react(func(cursor string, _ *http.Request) {
		if cursor == "a" {
			<-late
		}
	})
	got, words := searchAll(t, d, `{}`)
	if got != "figma/get_page figma/add_page linear/get_issue" || len(words) != 2 {
		t.Errorf("got %s %v", got, words)
	}
	for _, slow := range []string{"figma", "playwright"} {
		if want := slow + " did not answer in time. Search only in " + slow + " to wait longer for it"; words[slow] != want {
			t.Errorf("an agent reads %q, want %q", words[slow], want)
		}
		if s := serverStatus(t, client, slow); s.LastError != "" {
			t.Errorf("a server that is only slow: %+v", s)
		}
	}
	answer()
	// Five tools are enough, so nobody waits for playwright.
	if got, words := searchAll(t, d, `{"limit":5}`); got != "figma/get_page figma/add_page figma/get_user figma/drop_page linear/get_issue" || len(words) != 0 {
		t.Errorf("the next search: %s %v", got, words)
	}
	if asked := figma.news(); asked != "<><a><b>" {
		t.Errorf("asked for %s", asked)
	}
}

// A server that hangs causes no error for an agent that searches everywhere, so the service has a look.
func TestServerThatHangsInASearchIsNoticed(t *testing.T) {
	up := startPages(t, threePages())
	d, client := startGateways(t, map[string]*pagedServer{"figma": up}, func(d *Daemon) {
		d.proxy.searchLimit, d.proxy.retries.limit = 100*time.Millisecond, 50*time.Millisecond
		d.proxy.retries.first, d.proxy.retries.longest = 20*time.Millisecond, time.Hour
	})
	up.react(func(cursor string, req *http.Request) {
		if cursor == "a" {
			<-req.Context().Done()
		}
	})
	searchAll(t, d, `{}`)
	waitFor(t, "the reason in the status", func() bool {
		return serverStatus(t, client, "figma").LastError == "context deadline exceeded"
	})
}

// An error on a later page leaves tools that still work. Status must nevertheless warn about the
// missing ones and the service must keep trying until the server gives the whole list.
func TestStatusWarnsAboutAnIncompleteList(t *testing.T) {
	for name, last := range map[string]string{
		"the server forgot its own cursor": `"error":{"code":-32602,"message":"cursor expired"}`,
		"the server refused the page":      `"error":{"code":-32603,"message":"out of order"}`,
		"the page has no list":             `"result":{}`,
		"an entry has no name":             `"result":{"tools":[null]}`,
		"the list is unreadable":           `"result":{"tools":"broken"}`,
	} {
		t.Run(name, func(t *testing.T) {
			up := startPages(t, map[string]string{"": page(`"a"`, "get_page"), "a": last})
			d, client := startGateway(t, up, 0)
			setPauses(d, time.Hour, 2*time.Hour)
			if got, words := search(t, d, ""); got != "get_page" || words == "" {
				t.Errorf("partial search: %q %q", got, words)
			}
			s := serverStatus(t, client, "figma")
			if useful, _ := d.mayTry("figma", false); !useful || s.LastError == "" || s.ToolCount != 1 {
				t.Errorf("retry %t, tools %d, error %q", useful, s.ToolCount, s.LastError)
			}
			up.set(threePages())
			if got, words := search(t, d, ""); got != "get_page add_page get_user drop_page" || words != "" {
				t.Errorf("after repair: %q %q", got, words)
			}
			if s := serverStatus(t, client, "figma"); s.LastError != "" || s.ToolCount != 4 {
				t.Errorf("after repair: %d tools, error %q", s.ToolCount, s.LastError)
			}
		})
	}
}
