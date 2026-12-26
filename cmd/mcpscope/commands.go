package main

import (
	"flag"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// action is the work of a command, with the arguments that are left after the flags.
type action = func(args []string) error

// command is one entry of the command table. Dispatch, help, completion and the hint for a
// mistyped name all read this table, so that they cannot disagree.
type command struct {
	name    string
	args    string // such as "<server> [name]"; also drives the argument check and completion
	summary string
	about   string
	example string
	aka     string // the word that the app uses, only for the hint
	// setup adds the flags to fs and returns the work, which runs after fs is parsed.
	setup func(fs *flag.FlagSet) action
	// wraps marks a command whose arguments are another command line, so their order counts.
	wraps bool
	// app marks a command that needs the desktop app, which is only for macOS.
	app bool
}

type commandGroup struct {
	title    string
	commands []command
}

func commandTable() []commandGroup {
	return []commandGroup{
		{"Everyday", everydayCommands()},
		{"Set up", setupCommands()},
		{"Inspect", inspectCommands()},
		{"Service", serviceCommands()},
		{"Advanced", advancedCommands()},
	}
}

// listed leaves out what this computer cannot have.
func (g commandGroup) listed() []command {
	return slices.DeleteFunc(g.commands, func(c command) bool { return c.app && goos != "darwin" })
}

func allCommands() []command {
	var out []command
	for _, g := range commandTable() {
		out = append(out, g.commands...)
	}
	return out
}

func findCommand(name string) (command, error) {
	var names []string
	for _, c := range allCommands() {
		if c.name == name {
			return c, nil
		}
		if c.aka == name && name != "" {
			return command{}, usagef("unknown command %q. Did you mean %q?", name, c.name)
		}
		names = append(names, c.name)
	}
	return command{}, usagef("unknown command %q%s\nSee all commands with: mcpscope help", name, didYouMean(name, names))
}

func everydayCommands() []command {
	return []command{
		{
			name: "status", setup: setupStatus,
			summary: "Show what is on, and what needs you",
			about:   "Without --repo it shows every connected repository.",
			example: "mcpscope status --repo web-app",
		},
		{
			name: "on", args: "<server>", aka: "enable", setup: setupSwitch(true),
			summary: "Turn a server on in a repository",
			about:   "Without --repo it changes the repository around the current folder, worktrees included.",
			example: "mcpscope on notion --repo web-app",
		},
		{
			name: "off", args: "<server>", aka: "disable", setup: setupSwitch(false),
			summary: "Turn a server off in a repository",
			about:   "Without --repo it changes the repository around the current folder, worktrees included.",
			example: "mcpscope off notion --repo web-app",
		},
		{
			name: "pause", args: "<server>", setup: setupPause(true),
			summary: "Stop a server in every repository at once",
			about:   "Its tools stop working at once, also in running chats. No config file changes.",
			example: "mcpscope pause notion",
		},
		{
			name: "resume", args: "<server>", setup: setupPause(false),
			summary: "Allow a paused server again",
			example: "mcpscope resume notion",
		},
		{
			name: "login", args: "<server>", setup: setupLogin,
			summary: "Sign in to a remote server, once for all agents",
			about:   "It opens the browser. With --ssh it signs in the service on another computer.",
			example: "mcpscope login notion",
		},
		{
			name: "logout", args: "<server>", setup: setupLogout,
			summary: "Sign out of a remote server",
			about:   "It works only on this computer. To end the access at the provider too, do that in your account there.",
			example: "mcpscope logout notion",
		},
		{
			name: "open", args: "[section] [name]", aka: "app", setup: setupOpen, app: true,
			summary: "Open the desktop app, also at one server or repository",
			about: `The sections are overview, repos, servers, activity, connect, health, backups and settings. A name
works with repos, servers, activity (of a server) and backups (the ID of a backup).`,
			example: "mcpscope open servers notion",
		},
		{
			name: "activity", aka: "log", setup: setupActivity,
			summary: "Show recent requests of your agents, or follow them live",
			example: "mcpscope activity --follow",
		},
		{
			name: "help", args: "[command]", setup: setupHelp,
			summary: "Show the flags and an example of a command",
			example: "mcpscope help status",
		},
	}
}

func setupCommands() []command {
	return []command{
		{
			name: "init", setup: setupInit,
			summary: "Create the manifest, the file that lists servers and repositories",
			about:   "It starts with Notion as an example. Use --empty for a manifest without servers.",
			example: "mcpscope init --empty",
		},
		{
			name: "onboard", setup: setupOnboard,
			summary: "Import the servers that your agents already have",
			about: `Without --apply it only shows a plan, starts nothing and calls no server. It reads the global
settings of Claude Code, Codex, Antigravity, Cursor, VS Code and Claude Desktop.`,
			example: "mcpscope onboard --apply --servers notion,linear",
		},
		{
			name: "scan", args: "<folder>...", setup: setupScan,
			summary: "Find MCP settings in the repositories of a folder",
			about:   "It only reads files, and asks Git about them. It starts no server and calls none.",
			example: "mcpscope scan ~/dev",
		},
		{
			name: "adopt", args: "<repo-folder>", aka: "connect", setup: setupAdopt,
			summary: "Connect a repository, with a backup of the files it changes",
			about: `If the repository has remote servers of its own, this needs --takeover-foreign, which moves them to
MCPScope. Local servers, and servers with a key in the file, stay as they are. Files that Git tracks
are never changed. If Git tracks .mcp.json, this needs --claude-local-fallback instead. Other agents
whose file Git tracks are left out. Look first with --dry-run.`,
			example: "mcpscope adopt ~/dev/web-app --servers notion,linear",
		},
		{
			name: "remove-repo", args: "<repo>", aka: "disconnect", setup: setupRemoveRepo,
			summary: "Disconnect a repository",
			about: `With --clean it also removes what MCPScope wrote into the repository, and your own servers that it
had replaced come back. Without it, the entries of MCPScope stay in the config files, and they do not
work any more. There is a backup first, and mcpscope restore brings the repository back. Name the
repository as mcpscope status shows it.`,
			example: "mcpscope remove-repo web-app",
		},
		{
			name: "agents", args: "[agent]...", setup: setupAgents,
			summary: "Show or choose the agents that get the servers of a repository",
			about: `Name every agent that should get them: claude, codex, agy (Antigravity) and opencode. An agent
that you leave out loses only the entries of MCPScope in its config file. Without --repo it is about
the repository around the current folder.`,
			example: "mcpscope agents claude codex --repo web-app",
		},
		{
			name: "trust", args: "[repo]", setup: setupTrust,
			summary: "Let Codex use the settings of a repository",
			about: `Codex ignores the settings in a folder that it does not trust. It asks about that only in a
terminal, and other programs that start it do not. Without a name it is about the repository
around the current folder. There is a backup first, and mcpscope restore takes the trust back.`,
			example: "mcpscope trust web-app",
		},
		{
			name: "add", args: "<name> [address] -- [command]...", setup: setupAdd, wraps: true,
			summary: "Add a remote or a local server",
			about: `A remote server has an address. It uses your sign-in if it needs one, or a key with --key-header.
A local server has a command, which stands behind two dashes:
  mcpscope add playwright -- npx -y @playwright/mcp
Write no key into the command line. MCPScope refuses what looks like one, but it cannot recognize
every key. A local server can take its key from a variable that is set where your agents start:
  mcpscope add figma --env 'API_KEY=${FIGMA_KEY}' -- npx -y figma-mcp
The new server is off in every repository.`,
			example: "mcpscope add notion https://mcp.notion.com/mcp",
		},
		{
			name: "remove", args: "<server>", setup: setupRemove,
			summary: "Take a server out of MCPScope and out of every repository",
			about: `It also deletes the sign-in and the key of the server. There is a backup first, and mcpscope
restore brings back everything but the sign-in. Look first with --dry-run.`,
			example: "mcpscope remove notion",
		},
		{
			name: "vault", args: "<set-header|clear-headers> <server> [header]", setup: setupVault,
			summary: "Store or clear the key of a server that has no sign-in page",
			about: `The key goes into the encrypted vault and never into the manifest. set-header needs --value-stdin
or --from-env. clear-headers deletes all keys of the server for good, and brings back the sign-in
that a key replaced.`,
			example: "mcpscope vault set-header sentry X-Api-Key --from-env SENTRY_KEY",
		},
		{
			name: "completion", args: "<zsh|bash|fish>", setup: setupCompletion,
			summary: "Complete commands, servers and repositories with the Tab key",
			about: `It prints a script. Load it in each new shell with one line in the settings of the shell:
  zsh   ~/.zshrc                    source <(mcpscope completion zsh)
  bash  ~/.bashrc                   eval "$(mcpscope completion bash)"
  fish  ~/.config/fish/config.fish  mcpscope completion fish | source`,
			example: "mcpscope completion zsh",
		},
	}
}

func inspectCommands() []command {
	return []command{
		{
			name: "doctor", aka: "health", setup: setupDoctor,
			summary: "Check the health of the whole setup",
			about:   "It exits with 1 when it finds a problem, and with 0 when there are only warnings.",
			example: "mcpscope doctor",
		},
		{
			name: "audit", args: "[repo-folder]", setup: setupAudit,
			summary: "Check which servers a repository gets, and from where",
			about: `Name a folder or a connected repository, or nothing for all of them. It only reads files, and
asks Git about them.`,
			example: "mcpscope audit ~/dev/web-app",
		},
		{
			name: "verify", args: "<repo> <server>", setup: setupVerify,
			summary: "Prove that a repository reaches a server",
			about:   "It checks the config files, the service and the sign-in, and then calls the server once.",
			example: "mcpscope verify web-app notion",
		},
		{
			name: "backups", args: "[list|delete] [backup-id]...", setup: setupBackups,
			summary: "List the backups of changed config files, or delete old ones",
			about: `Connecting, disconnecting, importing, moving, removing, starting over and mcpscope trust make a
backup. mcpscope agents makes one only when naming the agents again does not bring everything back.
A switch makes none: take it back with mcpscope on or off. delete takes backups away for good: those
that you name, or all that are older than --older-than. Of the old ones, those stay that have the
only copy of a server of yours.`,
			example: "mcpscope backups delete --older-than 30d",
		},
		{
			name: "restore", args: "[backup-id]", setup: setupRestore,
			summary: "Take a change back",
			about: `It takes back only what that change did, and keeps your later work. --last takes back the newest
change that has a backup, but never a restore. mcpscope help backups says which changes have one.
Take a switch back with mcpscope on or off. A restore makes a backup of its own first, so you can
undo it. See all backups with: mcpscope backups`,
			example: "mcpscope restore --last",
		},
		{
			name: "version", setup: setupVersion,
			summary: "Show the version of each part of MCPScope",
			example: "mcpscope version --json",
		},
	}
}

func serviceCommands() []command {
	return []command{
		{
			name: "service", args: "<status|install|uninstall|restart>", setup: setupService,
			summary: "Check, install, restart or remove the background service",
			about: `The service is a LaunchAgent on macOS and a systemd user unit on Linux. After an update of
MCPScope, a restart makes it run the new version. Agents go on with their work after it. Only a
tool call that runs at that moment fails. On a computer without systemd, your own start-up script
must keep mcpscope serve running.`,
			example: "mcpscope service restart",
		},
		{
			name: "serve", setup: setupServe,
			summary: "Run the service in this terminal",
			about: `When it starts, it rewrites the config files of the connected repositories. They lead agents to
base_url in the manifest, also with another --listen. A second service needs a manifest of its own:
with only another --state-dir, it writes its access token into these files, and the first service
then refuses the agents.`,
			example: "mcpscope serve --listen 127.0.0.1:8787",
		},
	}
}

func advancedCommands() []command {
	return []command{
		{
			name: "toggle", args: "<repo> <server> <on|off>", setup: setupToggle,
			summary: "Turn a server on or off in a repository, and choose how agents get it",
			about: `mcpscope on and mcpscope off are shorter, and they know the repository around the current folder.
With --exposure native, agents see the server itself, in new sessions. With gateway, running
agents reach it live, through the gateway. Name the repository as mcpscope status shows it.`,
			example: "mcpscope toggle web-app notion on --exposure gateway",
		},
		{
			name: "disallow", args: "<server>", setup: setupDisallow,
			summary: "Take back that the service may run the command of a local server",
			about: `mcpscope toggle --exposure gateway --approve-stdio gives this permission. Without it, the command
ends at once where the service runs it, and agents start the server themselves, in new sessions.`,
			example: "mcpscope disallow playwright",
		},
		{
			name: "kill", args: "<server> <on|off>", setup: setupKill,
			summary: "Pause (on) or resume (off) a server everywhere",
			about:   "The same as mcpscope pause and mcpscope resume.",
			example: "mcpscope kill notion on",
		},
		{
			name: "events", setup: setupEvents,
			summary: "Print each change of the state, for programs that show it",
			about: `It connects again by itself after the service was away. With --json it prints one object per
line: hello, change, activity or offline.`,
			example: "mcpscope events --json",
		},
		{
			name: "broker", args: "<status|sync|login|logout|activity> [server]", setup: setupBroker,
			summary: "Talk to the running service",
			about: `status lists the servers that the service has, and sync makes it read the manifest again. login,
logout and activity work like the everyday commands with these names. login --ssh signs in the
service on another computer with the browser of this one.`,
			example: "mcpscope broker login notion --ssh my-linux-host",
		},
		{
			name: "cache", args: "<stats|clear|mode> [on|off]", setup: setupCache,
			summary: "Show or clear the cache, or choose if it keeps read-only tool results",
			example: "mcpscope cache mode on",
		},
		{
			name: "render", setup: setupRender,
			summary: "Rewrite the config files of the connected repositories",
			about:   "A file that MCPScope may not change stays as it is. The command then names it and exits with 1.",
			example: "mcpscope render --repo web-app",
		},
		{
			name: "add-repo", args: "<repo-folder>", setup: setupAddRepo,
			summary: "Connect a repository, but leave its own servers alone; adopt can take them over",
			example: "mcpscope add-repo ~/dev/web-app --servers notion",
		},
		{
			name: "import-b3", args: "<b3-manifest>", setup: setupImportB3,
			summary: "Create the manifest with the servers and repositories of a B3 manifest",
			about: `B3 is another tool that writes MCP settings into repositories. If there is a manifest of MCPScope
already, the command stops, or replaces it with --force.`,
			example: "mcpscope import-b3 repo-capability-manifest.json --catalog-only",
		},
		{
			name: "migrate-home", setup: setupMigrateHome,
			summary: "Copy the files of MCPScope 0.2 to the current place",
			about: `The old settings, key store and backups stay where they were. Only the old files in the
repositories go away, and mcpscope restore brings those back.`,
			example: "mcpscope migrate-home --dry-run",
		},
		{
			name: "stdio-shim", args: "-- <command>...", setup: setupStdioShim, wraps: true,
			summary: "Start a local server for an agent; the config files use this",
			about:   "It needs --repo and --server.",
			example: "mcpscope stdio-shim --repo web-app --server playwright -- npx -y @playwright/mcp",
		},
	}
}

func manifestFlag(fs *flag.FlagSet) *string {
	return fs.String("manifest", manifest.DefaultManifestPath(), "manifest `file`")
}

func stateDirFlag(fs *flag.FlagSet) *string {
	return fs.String("state-dir", manifest.DefaultStateDir(), "state `folder`")
}

func jsonFlag(fs *flag.FlagSet) *bool {
	return fs.Bool("json", false, "print JSON")
}

// setupStatus only names the flags for help and completion: status.go parses them itself.
func setupStatus(fs *flag.FlagSet) action {
	manifestFlag(fs)
	jsonFlag(fs)
	fs.String("repo", "", "show only this `repo`, by name or path")
	return func([]string) error {
		var args []string
		fs.Visit(func(f *flag.Flag) { args = append(args, "--"+f.Name+"="+f.Value.String()) })
		return cmdStatus(args)
	}
}
