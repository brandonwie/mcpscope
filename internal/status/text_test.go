package status

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/term"
)

func text(s *Snapshot, repo string, colour bool) string {
	var out bytes.Buffer
	WriteText(&term.Printer{W: &out, Colour: colour}, s, repo)
	return out.String()
}

// mixed has one of everything that a person can see.
func mixed() *Snapshot {
	row := func(s Server, tools int) Server { s.ToolCount = tools; return s }
	paused, local := remote("sentry", "disabled"), remote("postgres-local", "")
	paused.Killed, local.Transport = true, "stdio"
	failing := remote("github", "authenticated")
	failing.LastError, failing.Connected = "upstream github HTTP 500", false
	catalog := []Server{
		row(remote("figma", "vaulted_header"), 1), failing, remote("linear", "sign_in_required"),
		row(remote("notion", "authenticated"), 66), local, paused,
	}
	info := map[string]ServerInfo{}
	for i := range catalog {
		info[catalog[i].Name] = catalog[i].ServerInfo
		catalog[i].UsedBy = []string{"web-app"}
	}
	unused := remote("playwright", "")
	unused.UsedBy = []string{}
	api := repo("api-server", "figma", "github", "linear", "notion", "postgres-local", "sentry")
	api.Vendors = []string{"agy", "claude", "codex", "opencode"}
	api.Servers[3].Enabled = false
	docs, old, web := repo("docs-site", "linear", "notion"), repo("mobile-app", "linear"), repo("web-app", "notion")
	docs.TrackOnly, docs.Vendors, old.PathExists = true, nil, false
	web.Vendors = []string{"codex", "claude"}
	web.Worktrees = []Worktree{{Path: "/code/login", Branch: "feature/login"}, {Path: "/code/review", Branch: "detached"}}
	repos := []Repo{api, docs, old, web}
	for _, r := range repos {
		for i := range r.Servers {
			r.Servers[i].ServerInfo = info[r.Servers[i].Name]
		}
	}
	s := online(append(catalog, unused), repos...)
	s.Attention = attention(s)
	return s
}

func TestText(t *testing.T) {
	t.Setenv("HOME", "/code")
	want := `3 things need your attention, and 1 server is paused.

  ! The last request to github failed
    github has a problem of its own (HTTP 500), so agents in api-server may not
    be able to use it. Try again later.
    mcpscope verify api-server github

  ! linear is signed out
    Agents in api-server cannot use it until you sign in.
    mcpscope login linear

  ! The folder of mobile-app is missing
    ~/mobile-app was moved or deleted, so MCPScope cannot update it.
    mcpscope remove-repo mobile-app

  - sentry is paused everywhere
    Agents in api-server cannot use it until you resume it.
    mcpscope resume sentry

api-server  ~/api-server  all agents
  on      figma           key saved    1 tool
  on      github          failing
  on      linear          signed out
  off     notion          signed in
  on      postgres-local  local
  paused  sentry          remote

docs-site  ~/docs-site  read only
  on      linear          remote
  on      notion          remote

mobile-app  ~/mobile-app  folder not found

web-app  ~/web-app  Claude Code, Codex  2 worktrees
  on      notion          signed in   66 tools

Not used in any repository: playwright
`
	plain := text(mixed(), "", false)
	if plain != want {
		t.Errorf("got\n%s\nwant\n%s", plain, want)
	}
	if got := regexp.MustCompile(`\x1b\[\d+m`).ReplaceAllString(text(mixed(), "", true), ""); got != plain {
		t.Errorf("colour moves the columns:\n%s", got)
	}
}

// Not every problem has a command.
func TestTextWithoutACommand(t *testing.T) {
	t.Setenv("HOME", "/code")
	s := online(nil, withOldKey(repo("web-app"), ""))
	s.Attention = attention(s)
	want := `1 thing needs your attention.

  ! An agent in web-app uses an old key
    It gets no servers. Close and start it again.

web-app  ~/web-app  Claude Code
  no servers yet
`
	if got := text(s, "", false); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestTextOfOneRepo(t *testing.T) {
	t.Setenv("HOME", "/code")
	only := func(slug string) string {
		s := mixed()
		for _, r := range s.Repos {
			if r.Slug == slug {
				s.Repos = []Repo{r}
			}
		}
		return text(s, slug, false)
	}
	want := `Everything works in web-app.

web-app  ~/web-app  Claude Code, Codex  2 worktrees
  on  notion  signed in  66 tools

Worktrees
  feature/login  ~/login
  detached       ~/review
`
	if got := only("web-app"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	// linear is signed out and on here, but agents of a read-only repo do not use MCPScope.
	if got := only("docs-site"); !strings.HasPrefix(got, "Everything works in docs-site.\n") {
		t.Errorf("read-only repo: %s", got)
	}
	if got := only("mobile-app"); !strings.HasPrefix(got, "1 thing needs your attention in mobile-app.\n") || strings.Contains(got, "linear") {
		t.Errorf("missing repo: %s", got)
	}
	if got := only("api-server"); !strings.HasPrefix(got, "2 things need your attention in api-server, and 1 server is paused.\n") {
		t.Errorf("repo with problems: %s", got)
	}
}

// The agents of a read-only repo do have the server, although MCPScope does not give it to them.
// The names and the agents of a repository do not fit into one line when its folder is far down.
func TestTextOfALongFolder(t *testing.T) {
	r := repo("web-app", "notion")
	r.AbsPath = "/srv/" + strings.Repeat("deep/", 14) + "web-app"
	got := text(online([]Server{remote("notion", "authenticated")}, r), "", false)
	if !strings.Contains(got, "/deep/web-app\n  ") || strings.Contains(got, "␊") {
		t.Errorf("got\n%s", got)
	}
}

func TestUnusedServers(t *testing.T) {
	readOnly, off := repo("docs-site", "linear"), repo("web-app", "notion")
	readOnly.TrackOnly, off.Servers[0].Enabled = true, false
	s := online([]Server{remote("linear", "authenticated"), remote("notion", "authenticated"), remote("sentry", "authenticated")}, readOnly, off)
	if got := text(s, "", false); !strings.HasSuffix(got, "\nNot used in any repository: notion, sentry\n") {
		t.Errorf("got\n%s", got)
	}
}

func TestTextOfALocalServer(t *testing.T) {
	s := localServer("shim", false)
	if got := text(s, "", false); !strings.Contains(got, "\n  on  postgres-local  local\n") || !strings.Contains(got, "\n  on  postgres-local  failing\n") {
		t.Errorf("only the agents of web-app notice the failure:\n%s", got)
	}
	s.Repos = s.Repos[:1]
	if got := text(s, "api-server", false); !strings.HasPrefix(got, "Everything works in api-server.\n") {
		t.Errorf("api-server starts the server itself:\n%s", got)
	}
	// With both repos affected, the advice for one of them must not name the other.
	s = localServer("daemon_managed", false)
	s.Repos = s.Repos[1:]
	if got := text(s, "web-app", false); !strings.Contains(got, "mcpscope verify web-app postgres-local") || strings.Contains(got, "api-server") {
		t.Errorf("web-app is not alone in its own status:\n%s", got)
	}
}

// A refused call is only a notice: the server works, and nobody has to do anything.
func TestTextOfARefusedCall(t *testing.T) {
	s := online([]Server{refused("deepwiki", false)}, repo("web-app", "deepwiki"))
	s.Attention = attention(s)
	want := `Everything works except for 1 thing.

  - deepwiki refused the tool ` + "`private`" + ` (HTTP 401)
    It shows its tools to everybody, but this call of an agent failed. If it
    needs an API key, save one.
    mcpscope vault set-header deepwiki <header> --value-stdin

web-app  /code/web-app  Claude Code
  on  deepwiki  remote  3 tools
`
	if got := text(s, "", false); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestHeadline(t *testing.T) {
	paused, alsoPaused := remote("sentry", "disabled"), remote("figma", "disabled")
	paused.Killed, alsoPaused.Killed = true, true
	ignored := func(slug string, servers ...string) Repo { // Codex does not trust its folder
		r := repo(slug, servers...)
		r.trust = audit.NotTrusted
		for i := range r.Servers {
			r.Servers[i].agents = []string{"codex"}
		}
		return r
	}
	for want, s := range map[string]*Snapshot{
		"Everything works except for 1 thing.":     online([]Server{remote("linear", "authenticated")}, ignored("web-app", "linear")),
		"Everything works except for 2 things.":    online([]Server{paused}, ignored("web-app", "sentry")),
		"1 thing needs your attention.\n":          online([]Server{remote("linear", "sign_in_required")}, ignored("web-app", "linear")),
		"Everything works.":                        online(nil, repo("web-app")),
		"Everything works except what you paused.": online([]Server{paused}, repo("web-app", "sentry")),
		"1 thing needs your attention, and 2 servers are paused.": online(
			[]Server{paused, alsoPaused, remote("linear", "sign_in_required")}, repo("web-app", "figma", "linear", "sentry")),
		"MCPScope is not working.":                    {Catalog: []Server{paused}, Repos: []Repo{repo("web-app", "sentry")}},
		"1 thing needs your attention.":               online([]Server{remote("linear", "sign_in_required")}, repo("web-app", "linear")),
		"No repository is connected yet. Connect one": online(nil),
		"Everything works except for 2 things.\n\n  - deepwiki": online(
			[]Server{refused("deepwiki", false), paused}, repo("web-app", "deepwiki", "sentry")),
		"1 thing needs your attention, and 1 server is paused.": online(
			[]Server{refused("deepwiki", false), paused, remote("linear", "sign_in_required")}, repo("web-app", "deepwiki", "linear", "sentry")),
	} {
		s.Attention = attention(s)
		if got := text(s, "", false); !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
}

func TestAccess(t *testing.T) {
	for _, tc := range []struct{ signIn, tier, transport, want string }{
		{"authenticated", "broker", "http", "signed in"},
		{"sign_in_required", "broker", "http", "signed out"},
		{"none", "broker", "http", "remote"}, // it needs no sign-in
		{"vaulted_header", "vaulted_header", "http", "key saved"},
		{"header_missing", "vaulted_header", "http", "key missing"},
		{"daemon_offline", "broker", "http", "remote"},
		{"", "vendor_managed", "http", "agent signs in"},
		{"", "none", "http", "remote"},
		{"", "none", "stdio", "local"},
	} {
		sv := RepoServer{ServerInfo: ServerInfo{OAuthStatus: tc.signIn, AuthTier: tc.tier, Transport: tc.transport}}
		if got := access(sv, false); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

// People see these texts in the terminal, the panel and the window.
func TestWordsForPeople(t *testing.T) {
	internal := regexp.MustCompile(`(?i)daemon|broker|tier|stdio|kill|oauth|vendor|vault|manifest|track`)
	for _, r := range rules {
		if word := internal.FindString(r.title + " " + r.detail); word != "" {
			t.Errorf("%s says %q", r.code, word)
		}
	}
	s := mixed()
	for i := range 12 {
		s.Repos = append(s.Repos, repo(fmt.Sprintf("web-app-%d", i), "linear"))
	}
	s.Attention = attention(s)
	for _, line := range strings.Split(text(s, "", false), "\n") {
		if term.Width(line) > lineWidth {
			t.Errorf("longer than %d: %s", lineWidth, line)
		}
		if word := internal.FindString(line); word != "" {
			t.Errorf("%q in: %s", word, line)
		}
	}
}
