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
			example: "mcpscope logout notion",
		},
		{
			name: "open", args: "[section] [name]", aka: "app", setup: setupOpen, app: true,
			summary: "Open the desktop app, also at one server or repository",
			about:   "The sections are overview, repos, servers, activity, connect, health, backups and settings.",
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
			about: `Without --apply it only shows a plan. It reads the global settings of Claude Code, Codex,
Antigravity, Cursor, VS Code and Claude Desktop. It starts nothing and calls no server.`,
			example: "mcpscope onboard --apply --servers notion,linear",
		},
		{
			name: "scan", args: "<folder>...", setup: setupScan,
			summary: "Find MCP settings in the repositories of a folder",
			about:   "It only reads files. It starts nothing and calls no server.",
			example: "mcpscope scan ~/dev",
		},
		{
			name: "adopt", args: "<repo-folder>", aka: "connect", setup: setupAdopt,
			summary: "Connect a repository, with a backup of the files it changes",
			about: `It moves the remote servers of the repository to MCPScope and leaves every other server as
it is. Files that Git tracks are never changed. Look first with --dry-run.`,
			example: "mcpscope adopt ~/dev/web-app --servers notion,linear",
		},
		{
			name: "remove-repo", args: "<repo>", aka: "disconnect", setup: setupRemoveRepo,
			summary: "Disconnect a repository",
			about: `With --clean it also removes what MCPScope wrote into the repository, and your own servers that it
had replaced come back. There is a backup first, and mcpscope restore brings the repository back.`,
			example: "mcpscope remove-repo web-app",
		},
		{
			name: "agents", args: "[agent]...", setup: setupAgents,
			summary: "Show or choose the agents that get the servers of a repository",
			about: `Name every agent that should get them: claude, codex, agy (Antigravity) and opencode. An agent
that you leave out loses only what MCPScope wrote into its config file. Without --repo it is
about the repository around the current folder.`,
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
The settings never hold a key. A local server can take it from a variable that is set where your
agents start:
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
			about: `The key goes into the encrypted vault and never into the manifest. clear-headers also brings
back the sign-in that a key replaced.`,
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
			example: "mcpscope doctor",
		},
		{
			name: "audit", args: "[repo-folder]", setup: setupAudit,
			summary: "Check which servers a repository gets, and from where",
			about:   "Name a folder or a connected repository, or nothing for all of them. It only reads files.",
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
backup. A switch makes none: take it back with mcpscope on or off. delete takes backups away for
good: those that you name, or all that are older than --older-than. Of the old ones, those stay that
have the only copy of a server of yours.`,
			example: "mcpscope backups delete --older-than 30d",
		},
		{
			name: "restore", args: "[backup-id]", setup: setupRestore,
			summary: "Take a change back",
			about: `It takes back only what that change did, and keeps your later work. --last restores the newest
backup, without its ID. Connecting, disconnecting, importing, moving, removing, starting over and
mcpscope trust make one. Take a switch back with mcpscope on or off. A restore makes a backup of
its own first, so you can undo it. See all backups with: mcpscope backups`,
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
agents reach it live, through the gateway.`,
			example: "mcpscope toggle web-app notion on --exposure gateway",
		},
		{
			name: "disallow", args: "<server>", setup: setupDisallow,
			summary: "Take back that the service may run the command of a local server",
			about: `mcpscope toggle --approve-stdio gives this permission. Without it, the command ends at once where
the service runs it, and agents start the server themselves, in new sessions.`,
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
			about:   "login --ssh signs in the service on another computer with the browser of this one.",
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
			about:   "With --check it changes nothing and exits with 1 when a file is out of date.",
			example: "mcpscope render --repo web-app",
		},
		{
			name: "add-repo", args: "<repo-folder>", setup: setupAddRepo,
			summary: "Connect a repository, but leave its own servers alone; adopt takes them over",
			example: "mcpscope add-repo ~/dev/web-app --servers notion",
		},
		{
			name: "import-b3", args: "<b3-manifest>", setup: setupImportB3,
			summary: "Import servers and repositories from a B3 manifest",
			example: "mcpscope import-b3 repo-capability-manifest.json --catalog-only",
		},
		{
			name: "migrate-home", setup: setupMigrateHome,
			summary: "Move the files of MCPScope 0.2 to the current place",
			example: "mcpscope migrate-home --dry-run",
		},
		{
			name: "stdio-shim", args: "-- <command>...", setup: setupStdioShim, wraps: true,
			summary: "Start a local server for an agent; the config files use this",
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
