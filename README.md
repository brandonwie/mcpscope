<p align="center"><img src="macos/Resources/AppIcon.svg" width="112" alt=""></p>

# MCPScope

MCPScope is a Mac app and a command line tool for the MCP servers of your coding agents.
You sign in to each server once for Claude Code, Codex, Antigravity and OpenCode 2, and you choose which repositories can use it.
One small service on your own computer passes on the requests, and the menu bar, the window and the terminal always show the same state.

<p align="center"><img src="docs/images/window-repository.png" width="800" alt="The window of MCPScope with one repository: a switch for each server, the agents that get these servers, and the worktrees"></p>

## Install

There is no signed release. You build the app on your own Mac, or only the command line tool on macOS or Linux.

### Mac app

You need macOS 14 or newer, Go 1.24 or newer, and Xcode 16 or newer (or its Command Line Tools, `xcode-select --install`).

```sh
git clone https://github.com/brandonwie/mcpscope.git
cd mcpscope
bash scripts/build-app.sh --install
```

The script puts MCPScope into `/Applications` and the command `mcpscope` into `~/.local/bin`. Then open MCPScope from
the Applications folder. If you have no admin rights, use `--install-dir ~/Applications` in place of `--install`.
If your terminal does not find `mcpscope`, add the line `export PATH="$HOME/.local/bin:$PATH"` to `~/.zshrc`, and open
a new terminal window.

Your agents need the service, and the app runs it only while the app is open. To keep it running, turn on **Keep the
service running when MCPScope is closed** in the settings of the app.

### Only the command line tool, on macOS or Linux

You need Go 1.24 or newer, and `~/.local/bin` in your `PATH`.

```sh
git clone https://github.com/brandonwie/mcpscope.git
cd mcpscope
go build -o ~/.local/bin/mcpscope ./cmd/mcpscope
mcpscope service install
```

The last command starts the service now and each time you log in. The service is a LaunchAgent on macOS and a systemd
user service on Linux.

- **Linux without systemd**, such as a container: skip the last command, and start `mcpscope serve` from your own
  start-up script.
- **Linux that you use only over SSH:** run `loginctl enable-linger` once. Without it, systemd stops the service when
  you log out.
- **Linux without a browser:** first add or import a server there, as in the first steps below. Then sign in from
  another computer that has MCPScope and a browser: `mcpscope login notion --ssh my-linux-host`.

## First steps

In the window:

1. Open **Connect**. Choose the servers that your agents already have, and import them. If they have none, add one in
   **Servers** > **Add Server…**.
2. Drop a repository on the same page. MCPScope shows what will change. Then press **Connect**.
3. Open the page of the repository. In **Add Server…**, choose a server and then **In New Sessions**. This turns it on.
4. Press **Sign In** where MCPScope asks for it. One sign-in is enough for all agents. A server that needs none works
   without it.
5. Start a new session of your agent in that repository.

The same steps in the terminal. `notion` is an example: use the name of a server that `onboard --apply` imported. If it
imported none, add one before you turn it on: `mcpscope add notion https://mcp.notion.com/mcp`.

```sh
mcpscope onboard
mcpscope onboard --apply
mcpscope adopt ~/dev/web-app --dry-run
mcpscope adopt ~/dev/web-app
cd ~/dev/web-app
mcpscope on notion
mcpscope login notion
```

`onboard` shows the servers in the global settings of your agents, and `--apply` copies them to MCPScope. `--dry-run`
only shows what would change. `adopt` connects the repository, after a backup. `on` turns a server on in it, and `login`
opens your browser, if the server needs a sign-in. Then `mcpscope status` shows what a new session gets:

```text
Everything works.

web-app  ~/dev/web-app  all agents
  on  notion  signed in  3 tools
```

- **Your agents ask once.** Claude Code asks if it may use the servers in `.mcp.json`. Codex asks if you trust the
  folder. The servers work only after you agree, and `mcpscope status` says when Codex does not trust the folder yet.
  If Codex runs in a program that does not ask, use `mcpscope trust`, or **Let Codex Use It…** in the window.
- **Your own Codex settings can be in the way.** If Codex does not start in a repository, or cannot use a server there,
  look at `mcpscope status`. It names the server in your own Codex settings, and the command that removes it there. A
  server that is on in MCPScope is on in Codex too, also when your own Codex settings turn it off.
- **The import copies.** The servers also stay in the global settings of your agents. Every repository still has them,
  and the window calls that a problem. To remove the remote servers from Claude Code, Codex and Antigravity, after a
  backup, turn on **Also remove them from the global settings**, or use `mcpscope onboard --apply --prune-global`.
  Local servers stay there until you remove them yourself. Later, `mcpscope adopt ~/dev/web-app --prune-global` does
  this for one repository. It first says what the others lose, and goes on only with `--confirm prune`.
- **The import does not take everything.** It reads Claude Code, Codex, Antigravity, Cursor, VS Code and Claude
  Desktop, but not OpenCode. It takes a remote server with a key only if you add `--vault-headers`, or turn on **Also
  store the keys** in the window, and then stores the key encrypted. It never takes a local server with a key. You can
  add any server yourself with `mcpscope add`.
- **A repository can have its own remote servers.** Then `adopt` stops and changes nothing. With `--takeover-foreign`
  it makes a backup and moves them to MCPScope. Local servers, and servers with a key in the file, stay as they are.
  When you disconnect the repository with `--clean`, its own servers are back.

## Everyday use

<p align="center">
  <img src="docs/images/panel.png" align="top" width="270" alt="The panel in the menu bar: the state in the first line, and below it the repositories with a switch for each server">
  <img src="docs/images/window-overview.png" align="top" width="540" alt="The Overview page of the window: the state of MCPScope and the last requests of your agents">
</p>

| You want to | Panel in the menu bar | Window | Terminal |
| --- | --- | --- | --- |
| see if everything works | the first line | **Overview** | `mcpscope status` |
| turn a server on or off in a repository | its switch | its switch, on the page of the repository | `mcpscope on linear`<br>`mcpscope off linear` |
| stop a server in every repository | **Pause a Server Everywhere** | **Servers** > **Pause Everywhere** | `mcpscope pause notion`<br>`mcpscope resume notion` |
| sign in again | **Sign In** | **Servers** > **Sign In** | `mcpscope login notion` |
| add a server to MCPScope, or remove it | | **Servers** > **+** > **Add Server…**<br>**Servers** > the server > **More** > **Remove Server…** | `mcpscope add playwright -- npx -y @playwright/mcp`<br>`mcpscope remove playwright` |
| choose the agents of a repository | | **Agents**, on the page of the repository | `mcpscope agents claude codex` |
| disconnect a repository | | the three dots on its page > **Disconnect and Remove Entries…** | `mcpscope remove-repo web-app --clean` |
| see what your agents ask for | | **Activity** | `mcpscope activity --follow` |
| find out what is wrong | | **Health** | `mcpscope doctor` |
| take back a switch | **Undo** | **Undo** | turn it the other way |
| take back a connection, an import or a removal | | **Backups** > **Restore…** | `mcpscope restore --last` |

In the panel, type a name to find a server, and press Return to turn it on or off. In the terminal, `on`, `off` and
`agents` change the repository around the current folder. Add `--repo web-app` to name another one. `mcpscope help`
lists all commands, and `mcpscope help add` explains one of them. When a server does not answer, new sessions start
without a warning. `mcpscope status` names the server, and says what helps.

### When your agents notice a change

| You | What happens |
| --- | --- |
| turn a server off, or pause it | its tools stop working at once, also in running sessions. Claude Code and Codex still list them there, but MCPScope refuses each call |
| turn it on again | Claude Code, Antigravity and OpenCode have it with the next message, and Codex in the next session |
| turn on a server that is new in the repository | your agents have it in new sessions |
| turn a **Live** server on or off | your agents have it, or lose it, at once, also in running sessions |

On the page of a repository, each server has a menu with two choices. With **In New Sessions**, your agent loads the
tools of the server when a session starts. With **Live**, your agent has three tools from the entry `mcpscope`, and it
uses them to find and call the tools of all **Live** servers. In the terminal, `mcpscope on` uses **In New Sessions**
for a new server, and `mcpscope toggle web-app linear on --exposure gateway` uses **Live**.

### What MCPScope writes in a repository

| Agent | File |
| --- | --- |
| Claude Code | `.mcp.json` |
| Codex | `.codex/config.toml` |
| Antigravity | `.agents/plugins/mcpscope-repo/` |
| OpenCode 2 | `.opencode/opencode.json` |

- **Your own entries stay.** MCPScope changes only its entries in these files. The entry with the name `mcpscope` is
  for all **Live** servers together.
- **Git does not show the files.** They hold the access token of MCPScope, so it lists them in `.git/info/exclude`.
  If Git sees one after all, `mcpscope status` names the file and the command that helps.
- **Git can replace a hidden file without a question**, also your own `.mcp.json`. MCPScope then puts your servers from
  it into a backup, and `mcpscope doctor` names the backup.
- **A file that Git tracks does not change.** If your team shares `.mcp.json` in Git, `adopt` stops and names a way
  around it: `--claude-local-fallback` uses your private `~/.claude.json`. If another file is shared, `adopt` leaves
  out the agent of that file and says so.
- **Worktrees get the same servers**, a new one before the first agent starts there. To give a worktree its own
  switches, use `mcpscope adopt ~/dev/web-app-hotfix --confirm worktree`.
- **Read only:** `mcpscope adopt ~/dev/docs-site --shadow` shows the servers of a repository and changes no file there.

### Local servers

Your agent starts a local server itself, such as `npx -y @playwright/mcp`. For **Live**, the service must run it, and
you must allow that: `mcpscope toggle web-app playwright on --exposure gateway --approve-stdio`. To take the permission
back, use `mcpscope disallow playwright`. The service finds programs such as `npx` in the `PATH` that your terminal had
when the service was installed or started. After you change your `PATH`, run `mcpscope service restart` in a new
terminal window. If the app runs the service, quit the app and open it again.

### In T3 Code

T3 Code starts the same agents, so they find the servers of MCPScope by themselves.

- **A server is missing in a chat:** look at `mcpscope status` first. It also says when T3 Code leaves a server out.
- **Do not press Remove** in a warning of T3 Code. It turns the server off for all repositories, in Claude Code and
  Codex. To turn it on again there, open **Settings** > **Tools** > **Found in your agents**.
- **Do not add a server with the same name there.** Claude Code in T3 Code then uses that one, and Codex often too. The
  switches of MCPScope do not count for it.
- **The service did not run for a while:** start a new chat. A chat that rested for a few minutes works again too.
- **Codex has no servers in a repository:** it uses them only in a folder that it trusts, and T3 Code does not ask.
  `mcpscope trust` does it for the repository and its worktrees, and `mcpscope restore` takes it back.
- **Chats without servers:** a chat without a project, a folder without Git, and the first message to Antigravity.

## Update

In the folder that you cloned, get the new version and build it again. If you installed with
`--install-dir ~/Applications`, use that option here too, in place of `--install`:

```sh
git pull
bash scripts/build-app.sh --install
```

The script starts the app again if it was open. For only the command line tool, the second line is
`go build -o ~/.local/bin/mcpscope ./cmd/mcpscope`. A service that starts at login still runs the old version: restart
it with `mcpscope service restart`. Your agents go on with their work. If you start `mcpscope serve` yourself, end it
and start it again.

## Remove it without a trace

1. Take back what MCPScope changed: restore each backup that says `connected`, `imported servers`, `let Codex trust` or
   `kept lost servers`, the newest first. In the window, use **Backups** > **Restore…**. In the terminal,
   `mcpscope backups` lists them, and `mcpscope restore <backup-id>` takes one back. Your repositories and the global
   settings of your agents are then as before. Your own later changes stay. If MCPScope names a file that stays, delete
   it if you do not need it.
2. Turn off **Open at login** in the settings of the app, and quit the app.
3. Stop the service with `mcpscope service uninstall`. If your own script starts `mcpscope serve`, change the script.
4. Delete `~/.mcpscope`, `~/.local/bin/mcpscope`, MCPScope in the Applications folder, and the folder that you cloned.
   On a Mac, also delete what the build script left in `/tmp`: `mcpscope-build-*` and `MCPScope.app.backup-*`. The
   command `defaults delete dev.brandonwie.mcpscope` deletes the choices of the app. On Linux,
   `loginctl disable-linger` takes back `loginctl enable-linger`.
5. In your accounts at Notion, Linear and other providers, remove MCPScope from the connected apps.

## Where the data is

| Path | Holds |
| --- | --- |
| `~/.mcpscope/manifest.json` | your servers, repositories and switches, without keys |
| `~/.mcpscope/vault/` | your sign-ins and keys, encrypted, beside the key that opens them |
| `~/.mcpscope/backups/` | your config files from before a connection, an import or a removal, with the keys in them, not encrypted |
| `~/.mcpscope/run/`, `state/` and `logs/` | what the service needs to run, what is paused, notes on your config files that can hold the same keys, and the messages of the service |
| `~/Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist` | the installed service on macOS |
| `~/.config/systemd/user/dev.brandonwie.mcpscope.daemon.service` | the installed service on Linux |

The service listens on `127.0.0.1:8787`, only for your own computer. MCPScope has no account and no telemetry.

## Not in version 0.4

- MCPScope does not control other computers. Only `login --ssh` reaches one, to sign in there.
- No switch turns a server on in all repositories. You turn it on in each one.

## More

- [Security](SECURITY.md): what MCPScope stores, opens, runs and changes, and how to report a problem.
- [Architecture](docs/ARCHITECTURE.md): how the parts work together.
- [Changes](CHANGELOG.md): what is different from version 0.3.
- Work on the code: `go test -timeout 30m ./...` runs the tests, and `bash scripts/build-app.sh` builds the app without
  an install.
- [MIT license](LICENSE)
