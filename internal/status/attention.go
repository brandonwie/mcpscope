package status

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// Attention is one real problem, in words for a person, with the command that fixes it, if one does.
type Attention struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Server   string `json:"server,omitempty"`
	Repo     string `json:"repo,omitempty"`
	Action   string `json:"action"`
	Command  string `json:"command"`
	// Consequences or follow-up steps to show beside the command.
	Effect string `json:"effect,omitempty"`
	// Where a problem of a server is, when that is not each repository that uses it. It is a pointer, so that
	// items can be compared.
	Repos *[]string `json:"repos,omitempty"`

	first string // what to do before the command, only for the terminal: the app has its own way
}

// The severities, most severe first.
const (
	Critical = "critical" // nothing works
	Warning  = "warning"  // something does not work
	Info     = "info"     // nothing is broken: a person chose this, or can still choose
)

// GoesOn says what a service still does when its key store does not open any more.
const GoesOn = "The service goes on with the sign-ins and keys that it has in memory, but it cannot save new ones or start again."

var severities = []string{Critical, Warning, Info}

// A subject is one thing that can have a problem: the service, a server, or a repo. Three more are about
// what other apps do with them.
type subject struct {
	service *Snapshot
	server  *Server
	repo    *Repo
	files   *Repo // a repo with config files that are out of order
	inCodex *codexServer
	usedBy  []string  // the repos in which agents notice the problem
	t3      *t3Server // a server in T3 Code
	codex   *Repo     // a repo whose servers Codex ignores
	live    *Repo     // a repo without a gateway, although servers there need it
	hasT3   bool      // T3 Code is on this computer, so the words may name it
}

const t3OwnDetail = "{users} that one{where}, so the switches of MCPScope do not count there. Take it out or rename it in T3 Code: Settings > Tools."

// rules say what needs a person. The first rule that applies to a subject wins, so one
// problem is never two items. subject.words fills in the {names}.
var rules = []struct {
	applies                func(subject) bool
	code, severity, action string
	title, detail, command string
	effect                 string
}{
	{
		applies: func(s subject) bool { return s.service != nil && s.service.newer },
		code:    "settings_newer", severity: Critical,
		title:  "These settings are from a newer MCPScope",
		detail: "Open the newer one again, or update this one. Until then nothing can be changed, and the service cannot start again. Nothing is lost.",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.damaged != "" },
		code:    "settings_damaged", severity: Critical,
		title:   "MCPScope cannot use its settings file",
		detail:  "{damage}. Until it is repaired, nothing can be changed, and the service cannot start again.",
		command: "mcpscope doctor",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.oldData },
		code:    "old_data", severity: Critical, action: "move_data",
		title:   "Your settings are still in the folders of an older version",
		detail:  "The service does not start until you move them. Your sign-ins move with them.",
		command: "mcpscope migrate-home",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.keys.Err != nil && s.service.opens },
		code:    "key_store_damaged", severity: Warning,
		title:   "MCPScope cannot save into its key store",
		detail:  "{why}. The service works, but it saves no new sign-in and no key, and a sign-in that it renews is lost when it ends. {way}.",
		command: "{repair}",
	},
	{
		applies: func(s subject) bool {
			return s.service != nil && s.service.keys.Err != nil && s.service.BrokerReachable
		},
		code: "key_store_damaged", severity: Warning,
		title:   "MCPScope cannot open its key store",
		detail:  "{why}. " + GoesOn + " {way}.",
		command: "{repair}",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.keys.Err != nil },
		code:    "key_store_damaged", severity: Critical,
		title:   "MCPScope cannot open its key store",
		detail:  "{why}. The service does not start without it. {way}.",
		command: "{repair}",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.blocked },
		code:    "service_offline", severity: Warning, // it may well run
		title:   "The MCPScope service cannot be asked from here",
		detail:  "The system blocks the connection, as it does in a sandbox, so only a normal terminal can show the state of the servers.",
		command: "mcpscope status",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.stuck },
		code:    "service_offline", severity: Critical, action: "restart_service",
		title:   "The MCPScope service does not answer",
		detail:  "Agents cannot use the servers that go through MCPScope until it restarts.",
		command: "mcpscope service restart",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.noSocket != "" },
		code:    "service_offline", severity: Critical, // to start it again changes nothing
		title:  "The MCPScope service cannot start",
		detail: "Agents cannot use the servers that go through MCPScope, because {socket}.",
	},
	{
		applies: func(s subject) bool {
			return s.service != nil && !s.service.BrokerReachable && s.service.lastWords != ""
		},
		code: "service_offline", severity: Critical, action: "start_service",
		title:   "The MCPScope service cannot start",
		detail:  "It ended with this error: {last}.",
		command: "{start}",
	},
	{
		applies: func(s subject) bool { return s.service != nil && !s.service.BrokerReachable },
		code:    "service_offline", severity: Critical, action: "start_service",
		title:   "The MCPScope service is not running",
		detail:  "Agents cannot use the servers that go through MCPScope until it runs.",
		command: "{start}",
	},
	{
		applies: func(s subject) bool { return s.service != nil && s.service.DaemonOutdated },
		code:    "service_outdated", severity: Warning, action: "restart_service",
		title:   "The service runs a different version of MCPScope",
		detail:  "It runs {build}, so some features may not work until it restarts.",
		command: "mcpscope service restart",
	},
	{
		applies: func(s subject) bool { return s.server != nil && s.server.Killed },
		code:    "server_paused", severity: Info, action: "resume",
		title:   "{server} is paused {scope}",
		detail:  "Agents in {repos} cannot use it until you resume it.{direct}",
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
		applies: func(s subject) bool { return s.server != nil && failure.KeyRefused(s.server.LastError) },
		code:    "server_error", severity: Warning, action: "set_header",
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
		detail:  "{cause}, so agents in {repos} may not be able to use it.{fix}",
		command: "{help}",
	},
	{
		applies: func(s subject) bool {
			return s.server != nil && s.server.RefusedCall != nil && s.server.RefusedCall.OffersSignIn
		},
		code: "call_refused", severity: Info, action: "sign_in",
		title:   "{server} {refused}",
		detail:  "It shows its tools to everybody, but this call of an agent failed. Sign in for it.",
		command: "mcpscope login {server}",
	},
	{
		applies: func(s subject) bool { return s.server != nil && s.server.RefusedCall != nil },
		code:    "call_refused", severity: Info, action: "set_header",
		title:   "{server} {refused}",
		detail:  "It shows its tools to everybody, but this call of an agent failed. If it needs an API key, save one.",
		command: "mcpscope vault set-header {server} {header} --value-stdin",
	},
	{
		applies: func(s subject) bool { return s.repo != nil && !s.repo.PathExists },
		code:    "repo_missing", severity: Warning, action: "remove_repo",
		title:   "The folder of {repo} is missing",
		detail:  "{path} was moved or deleted, so MCPScope cannot update it.",
		command: "mcpscope remove-repo {repo}",
	},
	{
		applies: func(s subject) bool { return s.repo != nil && s.repo.unwritten.Exposed > 0 },
		code:    "git_sees_token", severity: Warning,
		title:   "Git sees the access token of MCPScope in {files}{repo}",
		detail:  "{problem}.{risk}",
		command: "{repair}", effect: "{effect}",
	},
	{
		applies: func(s subject) bool { return s.repo != nil && s.repo.unwritten.Problem != "" },
		code:    "files_not_written", severity: Warning,
		title:   "MCPScope could not write all config files of {repo}",
		detail:  "{problem}. Agents in {folders} may miss servers.",
		command: "{repair}",
	},
	{
		applies: func(s subject) bool { return s.repo != nil && s.repo.oldKey && s.repo.repair != "" },
		code:    "old_local_key", severity: Warning,
		title:   "An agent in {repo} uses an old key",
		detail:  "It gets no servers. Write its config files again, then close and start it.{chat}",
		command: "{write}",
	},
	{
		applies: func(s subject) bool { return s.repo != nil && s.repo.oldKey },
		code:    "old_local_key", severity: Warning,
		title:  "An agent in {repo} uses an old key",
		detail: "It gets no servers. Close and start it again.{chat}",
	},
	{
		applies: func(s subject) bool { return s.files != nil && len(s.files.leftAlone()) > 0 },
		code:    "file_changed", severity: Warning,
		title:   "{title}",
		detail:  "{detail}",
		command: "{command}",
	},
	{
		applies: func(s subject) bool { return s.files != nil },
		code:    "files_old", severity: Warning,
		title:   "{title}",
		detail:  "{detail}",
		command: "{command}",
	},
	{
		applies: func(s subject) bool { return s.t3 != nil && s.t3.off },
		code:    "off_in_t3code", severity: Info,
		title:  "{server} is turned off in T3 Code",
		detail: "Agents in T3 Code do not load it in {repos}. Turn it on there: Settings > Tools > Found in your agents.{alias}",
	},
	{
		applies: func(s subject) bool { return s.t3 != nil && s.t3.alias != "" },
		code:    "gateway_in_t3code", severity: Warning,
		title:  "T3 Code has its own {alias} in place of the Live gateway for {server}",
		detail: t3OwnDetail,
	},
	{
		applies: func(s subject) bool { return s.t3 != nil },
		code:    "also_in_t3code", severity: Warning,
		title:  "T3 Code has its own {server}",
		detail: t3OwnDetail,
	},
	{
		applies: func(s subject) bool {
			return s.inCodex != nil && s.inCodex.clash.Server != "" && len(s.inCodex.stayed) == len(s.inCodex.repos)
		},
		code: "codex_does_not_start", severity: Warning,
		title:   "{server} keeps Codex from starting",
		detail:  "Codex does not start in {repos}, because its own settings have {own} for {server} and MCPScope left {ours} for it there.",
		command: "{adopt}", effect: "The command takes that away.",
	},
	{
		applies: func(s subject) bool { return s.inCodex != nil && s.inCodex.clash.Server != "" },
		code:    "codex_does_not_start", severity: Warning,
		title:   "{server} keeps Codex from starting",
		detail:  "Codex does not start in {repos}, because its own settings have {own} for {server} and MCPScope has {ours} for it.",
		command: "codex mcp remove {server}", effect: "The command takes {out}.",
	},
	{
		applies: func(s subject) bool { return s.inCodex != nil && s.inCodex.ownKey },
		code:    "own_key_in_codex", severity: Warning,
		title:   "Codex has another key for {server}",
		detail:  "Codex cannot use {server} in {repos}, because its own settings have a key for it, and MCPScope does not know that one.",
		command: "codex mcp remove {server}", effect: "The command takes {out}.",
	},
	{
		applies: func(s subject) bool { return s.inCodex != nil },
		code:    "off_in_codex", severity: Warning,
		title:   "{server} is turned off in Codex",
		detail:  "The settings of Codex turn it off, so Codex leaves it out in {repos}. MCPScope turns it on there when it writes the config files again.",
		command: "mcpscope render",
	},
	{
		applies: func(s subject) bool { return s.codex != nil && len(s.codex.refusedTrees) > 0 },
		code:    "codex_worktree_refused", severity: Info,
		title:   "Codex ignores settings in worktrees of {repo}",
		detail:  "You told Codex not to trust {folders}. Only change this if you trust the files there.",
		command: "{trust}",
	},
	{
		applies: func(s subject) bool { return s.codex != nil && len(s.codex.clashes) > 0 },
		code:    "codex_not_trusted", severity: Info,
		title:   "Codex does not use the servers of {repo}",
		detail:  "{ignores} Before you change that, take {out}, or it will not start there.",
		command: "{remove} && mcpscope trust {repo}",
	},
	{
		applies: func(s subject) bool { return s.codex != nil && s.codex.trust == audit.Refused },
		code:    "codex_not_trusted", severity: Info,
		title:   "Codex does not use the servers of {repo}",
		detail:  "You told Codex not to trust the folder, so it ignores the settings in it.",
		command: "mcpscope trust {repo}",
	},
	{
		applies: func(s subject) bool { return s.codex != nil },
		code:    "codex_not_trusted", severity: Info,
		title:   "Codex does not use the servers of {repo}",
		detail:  "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps{such} do not.",
		command: "mcpscope trust {repo}",
	},
	{
		applies: func(s subject) bool { return s.live != nil },
		code:    "gateway_off", severity: Warning,
		title:   "No agent gets {servers} in {repo}",
		detail:  "The gateway is off. Agents need it for live servers.",
		command: "{native}", effect: "After the command, new sessions get {servers} without the gateway.",
	},
}

// attention lists what needs a person now, most severe first. Without a daemon the rows
// hold no live state, so what only the daemon knows drops out by itself.
func attention(s *Snapshot) []Attention {
	subjects := []subject{{service: s}}
	for i := range s.Catalog {
		if repos := s.missedIn(s.Catalog[i].Name); len(repos) > 0 || s.Catalog[i].Global {
			subjects = append(subjects, subject{server: &s.Catalog[i], usedBy: repos})
		}
	}
	inCodex := s.inCodex()
	s.addConfigFiles(inCodex)
	subjects = append(subjects, inCodex...)
	subjects = append(subjects, s.inT3Code()...)
	for i := range s.Repos {
		subjects = append(subjects, subject{repo: &s.Repos[i], hasT3: s.hasT3})
		if len(s.Repos[i].files) > 0 {
			subjects = append(subjects, subject{files: &s.Repos[i]})
		}
		if s.Repos[i].ignoredByCodex() {
			subjects = append(subjects, subject{codex: &s.Repos[i], hasT3: s.hasT3})
		}
		if len(s.Repos[i].cutOff()) > 0 {
			subjects = append(subjects, subject{live: &s.Repos[i]})
		}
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
			item.Effect = words.Replace(r.effect)
			if sub.server != nil {
				item.Server = sub.server.Name
				if item.Code == "server_paused" && sub.server.StdioMode == "direct" {
					item.Repos = &sub.usedBy
				}
			}
			if sub.t3 != nil {
				item.Server, item.Repos = sub.t3.name, &sub.t3.repos
			}
			if sub.inCodex != nil {
				item.Server, item.Repos = sub.inCodex.name, &sub.inCodex.repos
			}
			if repo := cmp.Or(sub.repo, sub.files, sub.codex, sub.live); repo != nil {
				item.Repo = repo.Slug
			}
			// A command can only restart an installed service. Every other one belongs to the program
			// that started it. Where none can be installed, `service restart` says what to do by hand.
			if r.action == "restart_service" && !s.installed && !s.byHand {
				item.first, item.Command = "First quit the MCPScope app, or the terminal that runs it.", "mcpscope service install"
				if goos != "darwin" {
					item.first = "First stop it in the terminal that runs it."
				}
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

// missedIn names the repos whose agents notice a problem of the server. In a read-only
// repo agents keep their own configs, in a missing folder there are none, and without the
// gateway they never get a server that needs it.
func (s *Snapshot) missedIn(server string) []string {
	var slugs []string
	for _, r := range s.Repos {
		if r.PathExists && !r.TrackOnly && slices.ContainsFunc(r.Servers, func(sv RepoServer) bool {
			return sv.Name == server && sv.Enabled && sv.throughMCPScope() && !r.cutsOff(sv)
		}) {
			slugs = append(slugs, r.Slug)
		}
	}
	return slugs
}

// A pause has its own notice. Otherwise a live server needs the gateway to reach any agent.
func (r *Repo) cutsOff(sv RepoServer) bool {
	return !r.GatewayEnabled && sv.Exposure == "gateway" && sv.Enabled && !sv.Killed && len(sv.agents) > 0
}

func (r *Repo) cutOff() (names []string) {
	if r.GatewayEnabled || !r.PathExists {
		return nil
	}
	for _, sv := range r.Servers {
		if r.cutsOff(sv) {
			names = append(names, sv.Name)
		}
	}
	return names
}

// throughMCPScope reports whether what the service says about a server matters in this repo.
// Agents start a local server themselves, unless it is behind the gateway or the service runs
// it. A pause also stops one that they start through MCPScope.
func (sv RepoServer) throughMCPScope() bool {
	return sv.Transport != "stdio" || sv.Exposure == "gateway" || sv.StdioMode == "daemon_managed" ||
		sv.StdioMode == "shim" && sv.Killed
}

// failing reports a last error that can keep agents from using the server.
func (row *Server) failing() bool {
	return failure.Matters(row.LastError, row.Connected, row.ToolCount)
}

func (s subject) words() *strings.Replacer {
	switch {
	case s.service != nil:
		build := s.service.DaemonVersion + ", not " + s.service.CLIVersion
		if s.service.DaemonVersion == s.service.CLIVersion {
			build = "another build of " + s.service.DaemonVersion
		}
		start := "mcpscope service install" // also starts a service that is installed
		if s.service.byHand {
			start = "mcpscope serve"
		}
		return strings.NewReplacer("{build}", build, "{start}", start, "{damage}", s.service.damaged,
			"{why}", s.service.keys.Why, "{way}", s.service.keys.Way, "{repair}", s.service.keys.Command, "{last}", s.service.lastWords, "{socket}", s.service.noSocket)
	case s.server != nil:
		header, headers := "<header>", "its key"
		if names := s.server.toSave; len(names) > 0 {
			header, headers = names[0], list(names)
		}
		why := failure.Server{Name: s.server.Name, Address: s.server.URL, Header: header, Log: s.server.log}.Explain(s.server.LastError)
		// A request that works clears the error.
		help, affected := "mcpscope status", "all folders"
		if len(s.usedBy) > 0 {
			help, affected = "mcpscope verify "+s.usedBy[0]+" "+s.server.Name, list(s.usedBy)
		}
		help = cmp.Or(why.Command, help)
		if why.Fix != "" {
			why.Fix = " " + why.Fix + "."
		}
		refused := ""
		if s.server.RefusedCall != nil {
			refused = s.server.RefusedCall.String()
		}
		scope, direct := "everywhere", ""
		if s.server.StdioMode == "direct" {
			scope = "for Live sessions"
			if note := DirectNotice(s.server.direct); note != "" {
				direct = " " + note
			}
		}
		return strings.NewReplacer("{scope}", scope, "{direct}", direct, "{server}", s.server.Name, "{repos}", affected, "{refused}", refused,
			"{header}", header, "{headers}", headers, "{cause}", why.Cause, "{fix}", why.Fix, "{help}", help)
	case s.files != nil:
		title, detail, command := s.files.filesInWords()
		return strings.NewReplacer("{title}", title, "{detail}", detail, "{command}", command)
	case s.t3 != nil:
		return strings.NewReplacer("{server}", s.t3.name, "{repos}", list(s.t3.repos), "{alias}", s.t3.alias, "{users}", s.t3.users, "{where}", s.t3.where)
	case s.inCodex != nil:
		c := s.inCodex.clash
		return strings.NewReplacer("{server}", s.inCodex.name, "{repos}", list(s.inCodex.places), "{own}", c.Own, "{ours}", c.Ours,
			"{out}", renderer.OutOfCodex(renderer.CodexClash{Server: s.inCodex.name}), "{adopt}", strings.Join(s.inCodex.stayed, " && "))
	case s.codex != nil:
		if len(s.codex.refusedTrees) > 0 {
			var folders, commands []string
			for _, path := range s.codex.refusedTrees {
				folders = append(folders, words.Path(path))
				commands = append(commands, "mcpscope trust "+words.ShellPath(path))
			}
			return strings.NewReplacer("{repo}", s.codex.Slug, "{folders}", list(folders), "{trust}", strings.Join(commands, " && "))
		}
		ignores, such := "It ignores the settings of a folder that it does not trust.", ""
		if s.codex.trust == audit.Refused {
			ignores = "You told Codex not to trust the folder, so it ignores the settings in it."
		}
		if s.hasT3 {
			such = " such as T3 Code"
		}
		return strings.NewReplacer("{repo}", s.codex.Slug, "{such}", such, "{ignores}", ignores,
			"{out}", renderer.OutOfCodex(s.codex.clashes...), "{remove}", renderer.RemoveFromCodex(s.codex.clashes...))
	case s.live != nil:
		servers, commands := s.live.cutOff(), []string{}
		for _, name := range servers {
			commands = append(commands, "mcpscope toggle "+s.live.Slug+" "+name+" on --exposure native")
		}
		return strings.NewReplacer("{repo}", s.live.Slug, "{servers}", list(servers), "{native}", strings.Join(commands, " && "))
	default:
		files, folders := s.repo.unwritten, "that folder"
		if files.Folders > 1 {
			folders = fmt.Sprint(files.Folders, " folders")
		}
		risk, several, chat := "", "", "" // T3 Code starts and closes its agents itself
		if files.Effect == "" {
			risk = " Whoever gets a commit with it gets the token too."
		}
		if files.Exposed > 1 { // the problem is about the first one
			several = fmt.Sprint(files.Exposed, " files of ")
		}
		if s.hasT3 {
			chat = " In T3 Code, start a new chat."
		}
		return strings.NewReplacer("{repo}", s.repo.Slug, "{path}", ShortPath(s.repo.AbsPath), "{files}", several, "{chat}", chat,
			"{problem}", failure.Clean(files.Problem), "{risk}", risk, "{effect}", files.Effect,
			"{folders}", folders, "{repair}", cmp.Or(files.Repair, "mcpscope doctor"), "{write}", s.repo.repair)
	}
}

// list joins names for a sentence: "a", "a and b", "a, b and c".
func list(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}
