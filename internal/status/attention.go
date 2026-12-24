package status

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/version"
)

// Attention is one real problem, in words for a person, with the command that fixes it.
type Attention struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Server   string `json:"server,omitempty"`
	Repo     string `json:"repo,omitempty"`
	Action   string `json:"action"`
	Command  string `json:"command"`
}

// The severities, most severe first.
const (
	Critical = "critical" // nothing works
	Warning  = "warning"  // something does not work
	Info     = "info"     // a person chose this
)

var severities = []string{Critical, Warning, Info}

// A subject is one thing that can have a problem: the service, a server, or a repo.
type subject struct {
	service *Snapshot
	server  *Server
	repo    *Repo
	usedBy  []string // the repos in which agents miss the server
}

// rules say what needs a person. The first rule that applies to a subject wins, so one
// problem is never two items. subject.words fills in the {names}.
var rules = []struct {
	applies                func(subject) bool
	code, severity, action string
	title, detail, command string
}{
	{
		applies: func(s subject) bool { return s.service != nil && s.service.stuck },
		code:    "service_offline", severity: Critical, action: "restart_service",
		title:   "The MCPScope service does not answer",
		detail:  "Agents cannot use the servers that go through MCPScope until it restarts.",
		command: "mcpscope service restart",
	},
	{
		applies: func(s subject) bool { return s.service != nil && !s.service.BrokerReachable },
		code:    "service_offline", severity: Critical, action: "start_service",
		title:   "The MCPScope service is not running",
		detail:  "Agents cannot use the servers that go through MCPScope until it runs.",
		command: "mcpscope service install", // also starts a service that is installed
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.DaemonOutdated },
		code:    "service_outdated", severity: Warning, action: "restart_service",
		title:   "The service runs a different version of MCPScope",
		detail:  "It runs {running}, not {installed}, so some features may not work until it restarts.",
		command: "mcpscope service restart",
	},
	{
		applies: func(s subject) bool { return s.server != nil && s.server.Killed },
		code:    "server_paused", severity: Info, action: "resume",
		title:   "{server} is paused everywhere",
		detail:  "Agents in {repos} cannot use it until you resume it.",
		command: "mcpscope resume {server}",
	},
	{
		applies: func(s subject) bool { return s.server != nil && s.server.OAuthStatus == "sign_in_required" },
		code:    "sign_in_required", severity: Warning, action: "sign_in",
		title:   "{server} is signed out",
		detail:  "Agents in {repos} cannot use it until you sign in.",
		command: "mcpscope login {server}",
	},
	{
		applies: func(s subject) bool { return s.server != nil && s.server.OAuthStatus == "header_missing" },
		code:    "header_missing", severity: Warning, action: "set_header",
		title:   "{server} needs its API key",
		detail:  "Agents in {repos} cannot use it until you save a value for {headers}.",
		command: "mcpscope vault set-header {server} {header} --value-stdin",
	},
	{
		applies: func(s subject) bool {
			return s.server != nil && strings.Contains(s.server.LastError, "rejected vaulted header")
		},
		code: "server_error", severity: Warning, action: "set_header",
		title:   "{server} does not accept the saved API key",
		detail:  "Agents in {repos} cannot use it until you save a new value for {headers}.",
		command: "mcpscope vault set-header {server} {header} --value-stdin",
	},
	{
		applies: func(s subject) bool { return s.server != nil && s.server.OAuthStatus == "unregistered" },
		code:    "server_error", severity: Warning, action: "restart_service",
		title:   "The service has not loaded {server}",
		detail:  "Agents in {repos} cannot use it until the service restarts.",
		command: "mcpscope service restart",
	},
	{
		applies: func(s subject) bool { return s.server != nil && s.server.failing() },
		code:    "server_error", severity: Warning,
		title:   "The last request to {server} failed",
		detail:  "{reason}, so agents in {repos} may not be able to use it.",
		command: "mcpscope verify {repo} {server}", // a request that works clears the error
	},
	{
		applies: func(s subject) bool { return s.repo != nil && !s.repo.PathExists },
		code:    "repo_missing", severity: Warning, action: "remove_repo",
		title:   "The folder of {repo} is missing",
		detail:  "{path} was moved or deleted, so MCPScope cannot update it.",
		command: "mcpscope remove-repo {repo}",
	},
}

// attention lists what needs a person now, most severe first. Without a daemon the rows
// hold no live state, so what only the daemon knows drops out by itself.
func attention(s *Snapshot) []Attention {
	subjects := []subject{{service: s}}
	for i := range s.Catalog {
		if repos := s.missedIn(s.Catalog[i].Name); len(repos) > 0 {
			subjects = append(subjects, subject{server: &s.Catalog[i], usedBy: repos})
		}
	}
	for i := range s.Repos {
		subjects = append(subjects, subject{repo: &s.Repos[i]})
	}
	items := []Attention{}
	for _, sub := range subjects {
		for _, r := range rules {
			if !r.applies(sub) {
				continue
			}
			item := Attention{Code: r.code, Severity: r.severity, Action: r.action}
			words := sub.words()
			item.Title, item.Detail, item.Command = words.Replace(r.title), words.Replace(r.detail), words.Replace(r.command)
			if sub.server != nil {
				item.Server = sub.server.Name
			}
			if sub.repo != nil {
				item.Repo = sub.repo.Slug
			}
			items = append(items, item)
			break
		}
	}
	slices.SortStableFunc(items, func(a, b Attention) int {
		return cmp.Or(
			cmp.Compare(slices.Index(severities, a.Severity), slices.Index(severities, b.Severity)),
			cmp.Compare(a.Repo, b.Repo),
			cmp.Compare(a.Server, b.Server),
		)
	})
	return items
}

// missedIn names the repos whose agents notice when the server fails. In a read-only
// repo agents keep their own configs, and in a missing folder there are none.
func (s *Snapshot) missedIn(server string) []string {
	var slugs []string
	for _, r := range s.Repos {
		if r.PathExists && !r.TrackOnly && slices.ContainsFunc(r.Servers, func(sv RepoServer) bool {
			return sv.Name == server && sv.Enabled
		}) {
			slugs = append(slugs, r.Slug)
		}
	}
	return slugs
}

func (s subject) words() *strings.Replacer {
	switch {
	case s.service != nil:
		running, installed := s.service.DaemonVersion, s.service.CLIVersion
		if running == installed {
			running, installed = running+" ("+s.service.DaemonCommit+")", installed+" ("+version.Commit()+")"
		}
		return strings.NewReplacer("{running}", running, "{installed}", installed)
	case s.server != nil:
		header := "<header>"
		if len(s.server.vaulted) > 0 {
			header = s.server.vaulted[0]
		}
		return strings.NewReplacer("{server}", s.server.Name, "{repos}", list(s.usedBy), "{repo}", s.usedBy[0],
			"{header}", header, "{headers}", list(s.server.vaulted), "{reason}", reason(s.server.LastError))
	default:
		return strings.NewReplacer("{repo}", s.repo.Slug, "{path}", ShortPath(s.repo.AbsPath))
	}
}

// failing reports a last error that can keep agents from using the server. An agent that
// hung up, or one request that a working server refused, does not.
func (row *Server) failing() bool {
	if row.LastError == "" || strings.HasSuffix(row.LastError, context.Canceled.Error()) {
		return false
	}
	return !row.Connected || !strings.HasPrefix(row.LastError, "upstream RPC error")
}

var (
	httpStatus  = regexp.MustCompile(`HTTP [1-5]\d\d`)
	unreachable = regexp.MustCompile(`no such host|connection re(fused|set)|no route to host|network is (unreachable|down)|time(d )?out|deadline exceeded|EOF`)
)

// reason starts a sentence that says why the last request failed.
func reason(lastError string) string {
	if code := httpStatus.FindString(lastError); code != "" {
		return "It answered with " + code
	}
	if unreachable.MatchString(lastError) {
		return "It did not respond"
	}
	text := []rune(strings.Join(strings.Fields(lastError), " "))
	if len(text) > 100 {
		text = append(text[:97], []rune("...")...)
	}
	return `It failed with "` + string(text) + `"`
}

// list joins names for a sentence: "a", "a and b", "a, b and c".
func list(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}
