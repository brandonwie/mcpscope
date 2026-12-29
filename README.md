<p align="center"><img src="macos/Resources/AppIcon.svg" width="112" alt=""></p>

# MCPScope

Choose which MCP servers your coding agents can use in each Git repository or in every folder on this computer.
Sign in to a remote server once for Claude Code, Codex, Antigravity and OpenCode 2. A service on your computer
handles the requests. Change a switch in the Mac menu bar, the app window or the terminal.

<p align="center"><img src="docs/images/window-repository.png" width="800" alt="A repository with project switches, Global links and the agents that receive these servers"></p>

## Install

There is no signed release. You build the app on your own Mac, or only the command line tool on macOS or Linux.

### Mac app

You need macOS 14 or newer, Go 1.24 or newer, and Xcode 16 or newer (or its Command Line Tools, `xcode-select --install`).

```sh
git clone https://github.com/brandonwie/mcpscope.git
cd mcpscope
bash scripts/build-app.sh --install
```

The script installs MCPScope in `/Applications` and links the command in `~/.local/bin` if the name is free.
Open MCPScope from Applications. Without admin rights, use `--install-dir ~/Applications` in place of `--install`.
If your terminal cannot find `mcpscope`, add `export PATH="$HOME/.local/bin:$PATH"` to `~/.zshrc` and open a new terminal.

By default, quitting the app stops its service. To keep using your servers after you quit, turn on **Keep the
service running when MCPScope is closed** in Settings. Quit waits for pending switches. If a change fails, the app
stays open and explains why. At logout or shutdown it waits up to five seconds and reports unfinished changes next time.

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
- **Linux over SSH.** To keep a systemd user service running after your last logout, use `loginctl enable-linger`.
- **Linux without a browser:** first add or import a server there, as in the first steps below. Then sign in from
  another computer that has MCPScope and a browser: `mcpscope login notion --ssh my-linux-host`.

## First steps

In the window:

1. In **Connect**, import the servers your agents already use. If there are none, open **Servers** > **Add Server…**.
2. In **Connect**, drop a Git repository on the page. Review the changes and press **Connect**.
   For a bare repository, choose the worktree that MCPScope suggests.
3. Open the repository page. Under **Add Server…**, choose a server and then **In New Sessions**.
4. Press **Sign In** if prompted. Start a new agent session in the repository.

In the terminal, first check what your agents already have. The second command imports those servers.

```sh
mcpscope onboard
mcpscope onboard --apply
```

Use an imported server name in place of `notion` below. If you have none, run
`mcpscope add notion https://mcp.notion.com/mcp` first. Replace `~/dev/web-app` with your repository.

```sh
mcpscope adopt ~/dev/web-app --dry-run
mcpscope adopt ~/dev/web-app
cd ~/dev/web-app
mcpscope on notion
mcpscope login notion
mcpscope status
```

`--dry-run` previews the changes. Without it, `adopt` makes a backup and connects the repository. Finish the sign-in
in your browser if the server needs one. Start a new agent session. Here is an example of what `status` can show.

```text
Everything works.

web-app  ~/dev/web-app  all agents
  on  notion  signed in  3 tools
```

- **Approve the repository.** Claude Code asks to use the servers in `.mcp.json`. Codex asks whether you trust the
  folder. If it does not ask, use `mcpscope trust` or **Let Codex Use It…**. Review all settings in `.codex` first.
- **If Codex will not start or skips a server**, run `mcpscope status` before you grant trust. A server with the
  same name or its own key can interfere. Save any key you need before using `codex mcp remove <server>`.
  It removes the server and its keys from Codex in every folder. Also check profiles and settings in subfolders.
  A repository switch can override a global “off” in Codex. Use `mcpscope off notion` to turn it off here.
- **Import leaves the originals in place.** To remove global copies from Claude Code, Codex and Antigravity,
  preview `mcpscope onboard --dry-run --prune-global`. This can remove remote servers you imported earlier,
  even if the import skips them this time. Local servers stay. Review what other repositories will lose before
  running `mcpscope onboard --apply --prune-global`. For just the servers of one repository, preview
  `mcpscope adopt ~/dev/web-app --prune-global --dry-run` and review the warning before using `--confirm prune`.
- **Import reads** Claude Code, Codex, Antigravity, Cursor, VS Code and Claude Desktop. For remote servers with keys,
  choose **Also store the keys** or add `--vault-headers`. MCPScope encrypts those keys. It skips local servers with keys.
- **If connecting would replace your own entries**, review the plan before adding `--takeover-foreign`. It backs up
  the entries it replaces, even for servers that are off. Local servers and entries with keys stay in place.
  Disconnect with `--clean` to bring back the servers MCPScope replaced.

## Use a server in every folder

<p align="center"><img src="docs/images/window-global.png" width="800" alt="Global shows which agents share each server and which projects will keep using it after Global ends"></p>

Open **Global** (⌘2) and choose a server. Select the agents that should have it, review the files, then confirm.
Each selected agent gets one personal entry per profile. MCPScope removes the matching entries it manages in
connected projects and their worktrees. Start a new agent session to pick up the change.

For example, suppose a server is on in `web-app`, off in `docs`, and absent from `tools`. With Global on, the
selected agents can use it in all three and in other folders. Turn Global off and `web-app` gets it back on,
`docs` gets it back off, and `tools` still has no entry. You can change the selected agents without first
turning Global off. Other agents keep their project settings. If a project uses both kinds of agents,
its row names each group. Turn Global off before editing the saved switch for that project. This also
applies when reconnecting the project or undoing an older change that would replace the saved switch.

```sh
mcpscope on notion --global --vendors claude,codex --dry-run
mcpscope on notion --global --vendors claude,codex
mcpscope off notion --global
```

- **Review the project list.** The preview separates projects that will be on, off or unlisted.
  With `--json` these lists are `project_on`, `project_off` and `project_unlisted`.
- **Review conflicts.** A personal entry with the same name might use another account. Replace it only if
  you have checked it. MCPScope saves the original and restores it when Global ends. From the terminal,
  preview with `--replace --dry-run`, then repeat with `--replace --plan-sha <reviewed-hash>`.
  Git-tracked files and project entries MCPScope does not own stay protected.
- **Choose supported servers.** Global works for remote servers handled by the service and local commands
  run through the MCPScope shim. Agents sharing a live gateway must use the same scope for that server.
  Pausing a server still stops it everywhere MCPScope handles requests.
- **Keep the backup.** Each change has an Undo in **Backups**. The first Global change upgrades the settings
  to schema version 2. Older builds cannot read them. Update the service and app together.

## Everyday use

<p align="center">
  <img src="docs/images/panel.png" align="top" width="270" alt="The panel in the menu bar: the state in the first line, and below it the repositories with a switch for each server">
  <img src="docs/images/window-overview.png" align="top" width="540" alt="The Overview page of the window: the state of MCPScope and the last requests of your agents">
</p>

| You want to | Panel in the menu bar | Window | Terminal |
| --- | --- | --- | --- |
| see if everything works | the first line | **Overview** | `mcpscope status` |
| turn a server on or off in a repository | its switch | its switch, on the page of the repository | `mcpscope on linear`<br>`mcpscope off linear` |
| use a server in every folder | **Global** on a covered row | **Global** | `mcpscope on notion --global`<br>`mcpscope off notion --global` |
| pause a server where MCPScope handles its calls | **Pause a Server Everywhere** | **Servers** > the server > **Pause Everywhere** | `mcpscope pause notion`<br>`mcpscope resume notion` |
| sign in again | **Sign In** | **Servers** > the server > **Sign In** | `mcpscope login notion` |
| add a server to MCPScope, or remove it | | **Servers** > **+** > **Add Server…**<br>**Servers** > the server > **More** > **Remove Server…** | `mcpscope add playwright -- npx -y @playwright/mcp`<br>`mcpscope remove playwright` |
| choose the agents of a repository | | **Agents**, on the page of the repository | `mcpscope agents claude codex` |
| disconnect a repository | | the three dots on its page > **Disconnect and Remove Entries…** | `mcpscope remove-repo web-app --clean` |
| see what your agents ask for | | **Activity** | `mcpscope activity --follow` |
| find out what is wrong | | **Health** | `mcpscope doctor` |
| take back a switch | **Undo** | **Undo** | turn it the other way |
| undo one change | | **Backups** > **Restore…** | `mcpscope backups`<br>`mcpscope restore <backup-id>` |

In the panel, type a name and press Return to switch a server. In the terminal, `on`, `off` and `agents` use the current
repository. Add `--repo web-app` to choose another. See `mcpscope help` for all commands or `mcpscope help add` for one.

- **A switch shows a warning.** The setting may be saved even if a config file or the service missed it. You can still
  undo it. Run `mcpscope status` for missing or changed files. Review edits before running `mcpscope render`.
  Choose **Show Details** to review a repair. In **Health**, use **Copy Command** for files left in an old folder
  or at risk of going into an npm package.
- **A change stopped halfway.** Run `mcpscope doctor`. Keep the backup it names. Fix the problem and follow its
  recovery command. `mcpscope restore --last` skips restores and copies of lost servers. To undo a restore, use the
  new ID it prints. If the order is unclear, choose an ID from `mcpscope backups`.
- **To clear old backups**, preview the list with `mcpscope backups delete --older-than 30d`. Add `--confirm delete`
  to delete for good. MCPScope names what it knows is only in a backup and keeps those backups and any it cannot check.
  Review the warning in **Backups** before choosing **Delete Permanently**. In the terminal, use
  `mcpscope backups delete <backup-id> --confirm lost` only if you accept the loss.
- **A server is slow.** A chat can wait up to six seconds and use the last known tools. If some are missing, run
  `mcpscope verify web-app notion` after the server recovers. In Codex, start a new chat.
- **A call stopped.** Check the result before repeating it. The server may already have made the change.
  If an answer exceeds 16 MB, ask for less data.

### When your agents notice a change

| You | What happens |
| --- | --- |
| turn a server off, or pause it | MCPScope refuses new calls through the service or shim at once. Claude Code and Codex can still list the tools in a running session |
| turn it on again | Claude Code, Antigravity and OpenCode can use it with the next message. Codex needs a new session |
| turn on a server that is new in the repository | your agents have it in new sessions |
| turn a **Live** server on or off | your agents have it, or lose it, at once, also in running sessions |

With `stdio_mode` set to `direct`, a pause reaches only **Live** uses of that server. In other repositories,
agents run the command themselves. Turn it off in those repositories to stop new chats from using it.
End existing chats to stop their copies.

On the page of a repository, each server has a menu with two choices. With **In New Sessions**, your agent loads the
tools of the server when a session starts. With **Live**, your agent has three tools from the entry `mcpscope`, and it
uses them to find and call the tools of all **Live** servers. In the terminal, `mcpscope on` uses **In New Sessions**
for a new server, and `mcpscope toggle web-app linear on --exposure gateway` uses **Live**.
If the gateway is off, choose **In New Sessions** and start a new session. A search can show part of a tool list
when a server stops responding. Check `mcpscope status` for the missing page.

### What MCPScope writes in a repository

| Agent | File |
| --- | --- |
| Claude Code | `.mcp.json` |
| Codex | `.codex/config.toml` |
| Antigravity | `.agents/plugins/mcpscope-repo/` |
| OpenCode 2 | `.opencode/opencode.json` |

- **Keep your own entries.** A rewrite leaves edited entries alone. When an agent leaves or you disconnect with
  `--clean`, an edited entry that still points to MCPScope can go too. The report names it and the backup keeps it.
- **Keep the access token out of Git.** MCPScope uses `.git/info/exclude`. It skips files Git tracks or still sees,
  and will not hide your own file in another worktree. For a shared `.mcp.json`, use `--claude-local-fallback`
  to write to your private `~/.claude.json`. Check `git status` before committing. If Git sees the token,
  follow `mcpscope status` and commit the removal after `git rm --cached`. If a commit ever contained the token,
  [replace it](SECURITY.md#what-it-opens).
- **Git can replace ignored files without asking.** Keep a copy of your own changes. MCPScope can recover servers
  it saw before Git replaced the file. Run `mcpscope doctor` for the backup ID.
- **Worktrees share the repository's switches.** The service writes files for new worktrees. For separate switches,
  use `mcpscope adopt ~/dev/web-app-hotfix --confirm worktree`. Disconnect it to inherit the main settings again.
- **Read only.** `mcpscope adopt ~/dev/docs-site --shadow` shows the servers without writing files there.
  If two copies of MCPScope manage the same folder, disconnect it on one computer without `--clean`.

### Local servers

By default, your agent starts local servers such as `npx -y @playwright/mcp`. For **Live**, the service runs the
command in the repository or worktree. Check the command first. Approval applies to that server across repositories.
Use `mcpscope toggle web-app playwright on --exposure gateway --approve-stdio` to grant it and
`mcpscope disallow playwright` to revoke it. After changing your `PATH`, run `mcpscope service restart` in a new
terminal. If the app runs the service, quit the app and open it again.

### In T3 Code

- **A server is missing.** Run `mcpscope status`. In T3 Code, **Remove** can turn it off for all repositories.
  Turn it back on in **Settings** > **Tools** > **Found in your agents**.
- **Two servers have the same name.** Claude Code uses the one in T3 Code. Codex can too if both use commands or
  both use addresses. Rename the duplicate in T3 Code. For **Live**, also check for a server named `mcpscope`.
- **Codex ignores a repository.** Run `mcpscope trust` in that folder. If Codex has no settings yet, first start it
  in a terminal. To undo trust, use the backup ID that the command prints.
- **An agent has an old access token.** Start a new chat. Outside T3 Code, quit and restart the agent.

## Update

In the folder that you cloned, get the new version and build it again. If you installed with
`--install-dir ~/Applications`, use that option here too, in place of `--install`:

```sh
git pull
bash scripts/build-app.sh --install
```

The script starts the app again if it was open. For only the command line tool, the second line is
`go build -o ~/.local/bin/mcpscope ./cmd/mcpscope`. A service that starts at login still runs the old version: restart
it with `mcpscope service restart`. Running sessions can continue. Check any interrupted call before repeating it.
If you start `mcpscope serve` yourself, press Ctrl-C and start it again. A second Ctrl-C stops it immediately.

## Remove MCPScope

1. Run `mcpscope backups`. Restore the changes you want to undo, newest first, with `mcpscope restore <backup-id>`.
   Include **let Codex trust** to undo trust and **imported servers** to recover global entries you removed.
   Disconnect each remaining repository with `mcpscope remove-repo web-app --clean`, using its own name.
   Check the files it lists. Recover any servers you still need before deleting the backups.
2. Turn off **Open at login** in the settings of the app, and quit the app.
3. If you installed the background service, run `mcpscope service uninstall`. Otherwise stop any `mcpscope serve`
   you started yourself and remove it from your start-up script.
4. Delete `~/.mcpscope` and the app or command you installed. Check `~/.local/bin/mcpscope` before removing its link.
   On macOS, `defaults delete dev.brandonwie.mcpscope` clears preferences. On Linux, run `loginctl disable-linger`
   only if you enabled it solely for MCPScope.
5. In your accounts at Notion, Linear and other providers, remove MCPScope from the connected apps.

## Where the data is

| Path | Holds |
| --- | --- |
| `~/.mcpscope/manifest.json` | your servers, repositories and switches. Keep keys out of this file |
| `~/.mcpscope/vault/` | your sign-ins and keys, encrypted, beside the key that opens them |
| `~/.mcpscope/backups/` | copies of config files from before a change. Any keys in those files are in plain text |
| `~/.mcpscope/run/`, `state/` and `logs/` | what the service needs to run, what is paused, notes on your config files that can hold the same keys, and the messages of the service |
| `~/Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist` | the installed service on macOS |
| `~/.config/systemd/user/dev.brandonwie.mcpscope.daemon.service` | the installed service on Linux |

By default the service listens on `127.0.0.1:8787` on your computer. MCPScope has no account or telemetry.
If the vault is on a disconnected disk, the running service uses sign-ins in memory. Reconnect the disk before a
restart. Check permission warnings with `mcpscope doctor` in a normal terminal and follow the repair it gives.

## Other computers

Global applies to this computer. Each computer needs its own setup. You can sign in remotely with `login --ssh`.

## More

- [Security](SECURITY.md): what MCPScope stores, opens, runs and changes, and how to report a problem.
- [Architecture](docs/ARCHITECTURE.md): how the parts work together.
- [Changes](CHANGELOG.md): what is different from version 0.3.
- [Testing and coverage](docs/TESTING.md) explains how to run the Go tests, Mac checks and end-to-end checks in
  temporary homes. `bash scripts/build-app.sh` builds the app without installing it.
- [MIT license](LICENSE)
