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
			about:   "Without --repo it lists all connected repositories. It flags missing and edited config files.",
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
			name: "default", args: "<server> <on|off>", setup: setupDefault,
			summary: "Choose a server default for this computer",
			about: `Applies to connected and future repositories whose agents can use the server. A repository's
own on or off choice takes priority. To follow the default again, run mcpscope toggle <repo> <server> inherit.
This does not resume a paused server or give the service permission to run a local command.`,
			example: "mcpscope default notion on",
		},
		{
			name: "pause", args: "<server>", setup: setupPause(true),
			summary: "Stop calls to a server through MCPScope",
			about:   "MCPScope stops its calls at once. Commands that agents run directly keep working. Turn them off in those repositories and end running chats. No config file changes.",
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
			about:   "If prompted, sign in within five minutes. With --ssh, use this browser to sign in on the remote host.",
			example: "mcpscope login notion",
		},
		{
			name: "logout", args: "<server>", setup: setupLogout,
			summary: "Sign out of a remote server",
			about: `It also ends a sign-in still open in your browser. To revoke access at the provider, use your
account there. To remove a stored key, use mcpscope vault clear-headers <server>.`,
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
			about: `Without --apply, review servers from Claude Code, Codex, Antigravity, Cursor, VS Code and Claude
Desktop. With --apply, the service can contact imported servers right away. --prune-global can
remove global copies even when a server is already in MCPScope and skipped for import.
Repeat any --manifest and --state-dir options when applying a plan. Use the same --state-dir to undo it.`,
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
			about: `Use --dry-run to see which entries would change. To replace your own entries, including those
for servers that are off, use --takeover-foreign. The backup keeps them. Local servers and servers
with a key in the file stay. If Git tracks or still sees .mcp.json, use --claude-local-fallback
to write to your own Claude Code settings instead. MCPScope skips other agents with shared files.`,
			example: "mcpscope adopt ~/dev/web-app --servers notion,linear",
		},
		{
			name: "remove-repo", args: "<repo>", aka: "disconnect", setup: setupRemoveRepo,
			summary: "Disconnect a repository",
			about: `Use the repository name shown by mcpscope status.
With --clean, MCPScope removes its entries and puts back the servers it replaced.
Without --clean, its entries stay but no longer work. A worktree that returns to a connected
repository gets that repository's servers instead. Check the report for files left behind.
To undo the disconnect, use mcpscope restore with the printed backup ID.`,
			example: "mcpscope remove-repo web-app",
		},
		{
			name: "agents", args: "[agent]...", setup: setupAgents,
			summary: "Show or choose the agents that get the servers of a repository",
			about: `With no names, show the current agents. To change them, list all the ones you want from claude,
codex, agy (Antigravity) and opencode. Without --repo this applies to the current repository.
For each agent you leave out, MCPScope removes its entries and puts back the servers it replaced.
If you would lose edits or approvals, it prints the backup ID for mcpscope restore.`,
			example: "mcpscope agents claude codex --repo web-app",
		},
		{
			name: "trust", args: "[repo]", setup: setupTrust,
			summary: "Let Codex use the settings of a repository",
			about: `Codex will use all settings in the repository's .codex folder. Check them before you agree.
Give a name or path, or run this in the repository. If a server in your own settings would stop
Codex from starting, fix that first. To undo trust, use mcpscope restore with the printed ID.`,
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
			about: `Check the effects with --dry-run. Removing a server deletes its sign-in and any unshared keys.
Use mcpscope restore with the printed ID to recover the server and its keys. Sign in again if needed.`,
			example: "mcpscope remove notion",
		},
		{
			name: "vault", args: "<set-header|clear-headers> <server> [header]", setup: setupVault,
			summary: "Store or clear keys for a remote server",
			about: `set-header encrypts the key. Give the header name and use --value-stdin or --from-env.
clear-headers removes the stored keys and restores the sign-in settings they replaced. It stops
if another server still needs a key. Give that server its own key first.`,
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
			about:   "It checks the config files and asks the service for a complete tool list. Missing pages fail the check.",
			example: "mcpscope verify web-app notion",
		},
		{
			name: "backups", args: "[list|delete] [backup-id]...", setup: setupBackups,
			summary: "List the backups of changed config files, or delete old ones",
			about: `Connections, disconnects, imports, removals, moves and trust changes make backups. So do some
agent changes and starting over with readable settings. Undo a switch with mcpscope on or off.
The suggested commands keep your --state-dir. Preview deletion with delete, then add --confirm delete
to delete for good. MCPScope names what it knows is only in a backup and keeps those backups, including
ones it cannot check. To give one up, name its ID and add --confirm lost. An age never overrides this.`,
			example: "mcpscope backups delete --older-than 30d",
		},
		{
			name: "restore", args: "[backup-id]", aka: "undo", setup: setupRestore,
			summary: "Take a change back",
			about: `Choose an ID from mcpscope backups. Only that change goes back. Later work stays.
Use the same --state-dir as the list. The suggested command includes it.
--last picks the newest change with a backup. It skips restores and copies of lost servers.
If the order is unclear or the newest change is already undone, it stops. Choose an ID instead.
To undo a restore, use the ID it prints. If nothing changed, there is no new backup.`,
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
MCPScope, a restart makes it run the new version. Agents go on with their work after it. A call in
progress can fail. Check the result before you repeat it. On Linux without systemd, run
mcpscope serve from your own start-up script.`,
			example: "mcpscope service restart",
		},
		{
			name: "serve", setup: setupServe,
			summary: "Run the service in this terminal",
			about: `At startup the service rewrites the config files of connected repositories. Agents use base_url
in the manifest even if --listen names another address. A second service needs its own manifest,
state folder, port and repositories. Press Ctrl-C to stop. A second Ctrl-C stops it immediately.`,
			example: "mcpscope serve --listen 127.0.0.1:8787",
		},
	}
}

func advancedCommands() []command {
	return []command{
		{
			name: "toggle", args: "<repo> <server> <on|off|inherit>", setup: setupToggle,
			summary: "Turn a server on or off in a repository, and choose how agents get it",
			about: `mcpscope on and mcpscope off are shorter, and they know the repository around the current folder.
Use inherit to clear this repository's choice and follow the computer default with native exposure.
With --exposure native, agents see the server itself, in new sessions. With gateway, running
agents reach it live, through the gateway. Name the repository as mcpscope status shows it.`,
			example: "mcpscope toggle web-app notion on --exposure gateway",
		},
		{
			name: "disallow", args: "<server>", setup: setupDisallow,
			summary: "Take back that the service may run the command of a local server",
			about: `mcpscope toggle --exposure gateway --approve-stdio gives this permission. The service stops the
server and agents start it in new sessions. If the service cannot stop it, the command says so.`,
			example: "mcpscope disallow playwright",
		},
		{
			name: "kill", args: "<server> <on|off>", setup: setupKill,
			summary: "Pause (on) or resume (off) calls through MCPScope",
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
			about:   "Use --check to preview. A refusal leaves that file alone and exits with 1. Other files may change.",
			example: "mcpscope render --repo web-app",
		},
		{
			name: "add-repo", args: "<repo-folder>", setup: setupAddRepo,
			summary: "Connect a repository and keep its own servers in place",
			example: "mcpscope add-repo ~/dev/web-app --servers notion",
		},
		{
			name: "import-b3", args: "<b3-manifest>", setup: setupImportB3,
			summary: "Create the manifest with the servers and repositories of a B3 manifest",
			about: `B3 is another tool that writes MCP settings into repositories. To replace an existing manifest,
use --force. It cannot replace settings from a newer version.`,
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
			summary: "Start a local server for an agent from its config file",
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
