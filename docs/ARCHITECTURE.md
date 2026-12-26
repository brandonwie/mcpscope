# Architecture of MCPScope 0.4

This page is for a person who wants to change the code. For users there is the [README](../README.md). Each statement
names its file, so that you can check it. A name without a folder or a file belongs to the one that the text named last.
If the page and the code disagree, the page is wrong. The page about [version 0.3](ARCHITECTURE_V03.md) is only history.

MCPScope signs in to each MCP server once for all agents: Claude Code, Codex, Antigravity and OpenCode. A switch turns
one server on or off in one repository. A remote server has an address, a local server is a command on your computer.

## 1. The parts

| Part | Folder | What it owns |
| --- | --- | --- |
| `mcpscope`, the command line tool | `cmd/mcpscope/` | the settings, the config files of agents, the backups and the status |
| `mcpscope serve`, the service | `internal/daemon/` | the requests of agents, pauses, sign-ins, the cache, the revision and the events |
| `mcpscope stdio-shim` | `internal/stdioshim/` | one local server for one session of an agent. The agent starts it |
| MCPScope.app | `macos/Sources/` | the panel, the windows, and a service of its own if no other one runs |

- **The first three are one Go program** with only the standard library. The app has a copy (`scripts/build-app.sh`).
- **The app has no rules about servers.** It runs `mcpscope` and decodes the JSON. It has no other way to read or change
  the state (`macos/Sources/MCPScopeCore/CLIRunner.swift`), so the app and the terminal always agree.
- **The service has two doors** (`routes` in `internal/daemon/daemon.go`). The socket has everything below `/api/v1/`,
  and only your user can open it. The port, `127.0.0.1:8787` unless the settings name another, has only `/mcp/` for
  agents and `/healthz`. Agents need an access token there, and web pages get an error (`secureProxy`, `refuseWebPage`).

The packages in `internal/` that you will need most:

| Package | What it does |
| --- | --- |
| `manifest` | reads, checks, locks and saves the settings, and knows the paths of all folders |
| `broker` | talks to the service, and defines the events |
| `status` | builds the one snapshot that the panel, the window and the terminal show |
| `renderer` | writes the config files of agents, and keeps a receipt of what it wrote |
| `migrate` | connects and disconnects repositories, makes backups and restores them |
| `oauth` | signs in with the browser (RFC 9728, RFC 8414, RFC 7591 and PKCE), renews sign-ins, and keeps the encrypted key store |
| `cache` | keeps the lists of each server in memory and, if you allow it, the results of tools that only read. `mcpscope cache mode on` allows it for all servers. `cache_mode` of one server in `manifest.json` counts more: `read_only` allows it, and `off` keeps also the lists of this server out of the cache |
| `audit`, `scanner`, `onboard` | find the servers that agents already have. `onboard` also imports them |
| `failure`, `words` | hold the words for errors and names, so that each text uses the same ones |

## 2. The way of a change

The diagram follows a switch from the panel, the window or the terminal until all three show it.

```mermaid
sequenceDiagram
    actor You
    participant App as App<br/>(panel and window)
    participant Tool as mcpscope
    participant File as manifest.json
    participant Service as mcpscope serve
    participant Agent as Agents
    alt In the panel or in the window
        You->>App: click the switch. Panel and window show the new position at once
        App->>Tool: mcpscope toggle web-app docs on --json
    else In the terminal
        You->>Tool: mcpscope on docs --repo web-app
    end
    Tool->>File: lock, change, save, unlock
    Tool->>Service: POST /api/v1/repos/web-app/servers/docs/enable
    Service->>File: read again
    Service->>Service: the status is different, so revision 41 becomes 42
    Service-->>Agent: notifications/tools/list_changed
    Service-->>App: change, revision 42 (through mcpscope events --json)
    App->>Tool: mcpscope status --json
    Tool-->>App: snapshot of revision 42, which panel and window show
    Service-->>You: mcpscope status and mcpscope events show it in the terminal
```

- **The app** shows the new position before the command ends. If the command fails, the switch goes back, and a message
  says why. Changes run one after the other (`change` in `macos/Sources/MCPScopeUI/Store/AppStore.swift`).
- **The command** first looks at the config files that the switch changes. If it may not write one, it does not turn the
  server on. Without the service it works too: the service reads the settings when it starts (`cmd/mcpscope/switch.go`).
- **Pause and resume** stop or allow a server in every repository. No switch or config file changes. The command needs
  the service, which writes `state/kills.json` (`cmd/mcpscope/pause.go`, `setGlobal` in `internal/daemon/daemon.go`).
- **An edit by hand:** every 2 seconds and at each request of an agent, the service compares the identity, time, size
  and mode of `manifest.json`. With a damaged file, remote servers keep the last good settings, and local servers that
  MCPScope runs stop, because the edit can forbid them. Without the file, all of them stop (`reloadManifest`).

## 3. The event stream

`GET /api/v1/events` on the socket sends server-sent events. Each one is a JSON object with `type` and `time`
(`events.go` and `changes.go` in `internal/daemon/`, `internal/broker/events.go`). There are three kinds:

| Kind | When | Its fields |
| --- | --- | --- |
| `hello` | first, once for each connection | `revision`, `instance_id`, `version`, `commit` |
| `change` | the status is different from before | the new `revision`, and `topics`: `auth`, `cache`, `config` or `servers` |
| `activity` | an agent sent a request for a server. A request through `stdio-shim` makes no event, because it never reaches the service. The service also reports its own work: `worktree/sync` when it wrote config files, when it has a new problem with them, and when no problem is left (`internal/daemon/worktree_watcher.go`), and `sign-in/save` when it could not save a renewed sign-in, and later when it could (`renewal.go`). Only a problem has an `error` | `activity` with `timestamp`, `server`, `repo`, `method`, `tool`, `cache_status`, `status_code`, `latency_ms`, `error`, `reason` (the error in words for a person) and `blocked` (why MCPScope itself refused: `paused`, `off`, `signed_out` or `key_missing`), but no arguments and no keys. For `worktree/sync`, `server` is the repository and `tool` is a note. For `mcpscope_list`, and for a search in all servers of the gateway, `server` is `gateway:<repository>` (`gateway.go`) |

- **The revision** starts at 1 with the service, and each change adds one. Compare it only within one `instance_id`.
- **An event does not hold the state.** After a `change`, read the status: it is at least as new (`internal/status/`).
- **A slow reader** does not hold up the service. Changes that wait become one, and only the newest 256 requests stay.
- **Silence:** the service sends `: ping` every 15 seconds. After 35 seconds without a line, a reader connects again.
- **Programs** use `mcpscope events --json`. It prints one line for each event, and connects again by itself. When the
  service goes away, it prints one line of a fourth kind, `offline` (`cmd/mcpscope/events.go`).

## 4. The state folder

The folder is `~/.mcpscope`. `MCPSCOPE_HOME` moves it, `MCPSCOPE_MANIFEST` moves only the settings, and
`MCPSCOPE_STATE_DIR` moves everything else (`internal/manifest/manifest.go`). Each folder has mode 0700 and each file
has mode 0600. Only `daemon.log`, which launchd or systemd makes, and the copy of a folder in a backup can differ.

| Path | What it holds | Code |
| --- | --- | --- |
| `manifest.json` | the settings: servers, repositories, agents and switches. MCPScope refuses it if it finds a key in it | `internal/manifest/manifest.go` |
| `manifest.json.<date>-<time>` | settings that MCPScope could not read. `mcpscope init --force` keeps them here when it starts over. This is no backup, so `mcpscope backups` does not show it | `createManifest` in `cmd/mcpscope/setup.go` |
| `manifest.json.lock`, `service.lock` | nothing. They let only one command at a time change the settings or the installed service | `WithLock` in `internal/manifest/manifest.go` |
| `vault/tokens.enc`, `vault/vault.key`, `vault/vault.lock` | the sign-ins and keys, encrypted with AES-256-GCM, the key that opens them, and a lock. `vault` can be a link to another disk. While that disk is away, the service that runs goes on from memory and saves nothing, and MCPScope does not start it again | `internal/oauth/store.go`, `damage.go`, `canStart` in `cmd/mcpscope/service.go` |
| `run/mcpscope.sock` | the socket of the service. Its whole path can have at most 103 characters, or 107 on Linux | `internal/daemon/daemon.go`, `startError` in `cmd/mcpscope/serve.go` |
| `run/local.token` | the access token of the agents | `internal/manifest/manifest.go` |
| `state/kills.json` | the servers on pause | `internal/daemon/daemon.go` |
| `state/open.json`, `state/refused.json` | which servers work without a sign-in, and the sign-ins that a server did not accept | `internal/daemon/open.go`, `accounts.go` |
| `state/moved.json` | the proof that the settings of version 0.2 moved, if somebody deletes the backup of the move | `internal/migrate/old_settings.go` |
| `state/receipts/<repository>.json` | what MCPScope wrote into the config files of agents | `internal/renderer/receipts.go` |
| `backups/<id>/` | `objects/` has the files and `dirs/` the folders from before one change, **not encrypted**, and `receipt.json` lists them. `written` has a line for each file of yours that the change wrote. For a removed server, `keys.enc` has its keys, encrypted. `servers/` has servers of yours that went away when Git replaced a file that it ignores. MCPScope makes a backup (`withBackup`) before it connects or disconnects a repository, imports or removes a server, restores a backup, moves the settings of version 0.2, starts over with settings that it can read, or lets Codex trust a repository (`mcpscope trust`). Another choice of agents keeps its backup only if the opposite choice would not bring everything back. A switch makes none | `change.go`, `backup.go`, `writes.go`, `remove.go` and `lost.go` in `internal/migrate/` |
| `logs/daemon.log` | the output of the service, if launchd, systemd or the app starts it. Nothing limits its size. If you run `mcpscope serve` yourself, the output goes to your terminal | `cmd/mcpscope/service.go`, `macos/Sources/MCPScopeApp/DaemonManager.swift` |
| `logs/stdio-<server>.log` | the messages of a local server that the service runs: 256 KiB, and one older file | `internal/daemon/stdio_bridge.go` |

## 5. The config files of agents

The repository and each linked worktree that is not connected itself get these files (`folders` in
`internal/renderer/receipts.go`). If `repos.<name>.worktrees` in `manifest.json` is `none`, only the connected folder
gets them. MCPScope sets that for a linked worktree that you connect on its own. A read only repository gets no files.

| Agent | File |
| --- | --- |
| Claude Code | `.mcp.json` |
| Codex | `.codex/config.toml` |
| Antigravity | `.agents/plugins/mcpscope-repo/mcp_config.json`, and `plugin.json` beside it |
| OpenCode | `.opencode/opencode.json` |

**When they change.** Each file has one entry for the gateway (section 6), unless `repos.<name>.gateway` in
`manifest.json` is `false`, and one for each server in `repos.<name>.servers`, also if it is off. There is none if the
server is behind the gateway or closed for this agent, or if each agent reaches it by itself (`enabledServersForVendor`
in `internal/renderer/renderer.go`). So a switch changes no file and works in sessions that run, except here:

- The first `on` or `off` of a server in a repository, `off --remove`, `remove` and another choice of agents change the
  files. Agents read them only when a session starts (`switch.go`, `remove.go`, `agents.go` in `cmd/mcpscope/`).
- `mcpscope toggle <repository> <server> on --exposure native` gives the agents the server itself, in new sessions.
  `--exposure gateway` works at once. With `native`, Codex sees a server that you turn on only in its next session.
- A local server with the `stdio_mode` `direct` (section 6) has an entry only while it is on. For Codex, the entry stays
  with `enabled = false`: without it, Codex would load a global server of that name (`internal/renderer/toml_edit.go`).
- If your own settings of Codex turn off a server that is on in a repository, and have no key for it, its entry there
  gets and keeps `enabled = true`. Codex reads both files, and that of the repository counts more (`codex_own.go`).

**How MCPScope writes them.** Only its own entries change. All others stay as they are (`json_edit.go`, `toml_edit.go`).

- An entry is its own if a receipt has its hash, or if it is exactly what MCPScope writes now (`author` in `shared.go`).
  If you changed one, or have one of the same name, MCPScope leaves the file alone and names the repair (`refuse.go`).
- The files hold the access token. So MCPScope gives them mode 0600, lists them in `.git/info/exclude`, and writes none
  that Git tracks or still shows (`exclude.go`). If that is `.mcp.json`, `mcpscope adopt --claude-local-fallback` uses
  `~/.claude.json` instead, or `.claude.json` in `CLAUDE_CONFIG_DIR`.
- A rule in `.gitignore`, or `git add -f`, can show such a file to Git later. The service notices that, and
  `mcpscope status` names the file with the command that takes the token out of Git (`internal/daemon/look_again.go`,
  `exposed.go` and `way_out.go` in `internal/renderer/`).
- The service also looks every two seconds whether somebody changed, broke or deleted a config file, and then
  `mcpscope status` tells what `mcpscope render --check` finds in that folder, but the service does not write the file
  back by itself (`checkFiles` in `internal/daemon/look_again.go`).
- It writes a new file and renames it, so nobody reads half of one. If another program changes the file just then,
  MCPScope starts again from the new text, at most 10 times (`Again` in `renderer.go`).
- The service gives a new worktree its files at once, without the lock of the settings (`begin.go`). Its next pass has
  the lock, saves the receipt, and puts right what a command changed meanwhile (`internal/daemon/worktree_watcher.go`).

**How MCPScope takes them back.** `mcpscope remove-repo <repository> --clean` takes out only its own entries, and the
files, folders and lines in `.git/info/exclude` that it made. An older file gets its old mode again.

- `CleanAgents` in `internal/renderer/renderer.go` does that for `Disconnect` in `internal/migrate/disconnect.go`.
  Servers of the owner that a connect had replaced come back (`internal/migrate/replaced.go`).
- Right before MCPScope writes a file of yours, it notes in the backup what that was and will be (`put` in `writes.go`).
  After an error all of that goes back. `mcpscope restore` takes one change back, and later work stays (`restore.go`).
- The next connect or `--clean` takes back a change that something stopped, or names the way to do it (`after_stop.go`).

## 6. What an agent gets

- **An address for each server**, `/mcp/r/<repository>/s/<server>` (`internal/daemon/proxy.go`). It is 404 for a local
  one without `stdio_mode` `daemon_managed`, or a remote one that each agent reaches by itself. The tools keep their
  names. If the server is off or paused, it has no tools, and the error of a call says how to turn it on (`refusal.go`).
- **One connection to each remote server** for all chats. The service gives each request a number of its own, and a token
  of its own for the news of its progress. So a cancel ends only the call of the agent that sent it, and the progress
  goes only to the agent that asked for it (`server_messages.go`). When a server says that its tools, prompts or resources
  changed, the next agent gets a fresh list. The same holds for the process of a local server that the service runs.
- **The gateway**, `/mcp/r/<repository>/gateway`, with three tools: `mcpscope_list`, `mcpscope_search_tools` and
  `mcpscope_call_tool`. A server that you add there works at once, also in a session that runs. The gateway refuses a
  server that the repository gets at its own address (`gateway.go`). A search gives up to 50 tools: `more` says that
  there can be others, and for one server `matches` is the number of all.
- **Local servers.** `stdio_mode` in `manifest.json` says who starts one. `shim` is the default: `mcpscope stdio-shim`
  starts it for the agent and follows the switches, also without the service (`internal/stdioshim/shim.go`). It waits
  up to 5 seconds for the instructions and the capabilities of the server, and then answers the agent without them. With
  `direct`, the agent starts it without MCPScope. With `daemon_managed`, or behind the gateway, the service runs it,
  once for each repository and worktree (`internal/daemon/stdio_bridge.go`). You must allow that: `toggle` with
  `--exposure gateway --approve-stdio` sets `allow_daemon_stdio`, and `mcpscope disallow <server>` takes it back.
- **A server that does not answer** is no error at the start of a chat. The agent waits at most 6 seconds and gets the
  last known tools, and the next agents do not wait. After a restart the service knows none, so each agent waits and
  gets no tools. When the server answers, they hear of it (`quiet.go`, `questions.go` in `internal/daemon/`).
- **After a restart of the service,** the sessions of agents go on, and agents hear what changed (`sessions.go`).
- **The cache** has the results of a tool only if you allow it (section 1) and the tool only reads. The server must have
  said so to this account since its last change of tools (`trust` and `onlyReads` in `tools.go`). A call of any other
  tool empties the results of the server (`readTool` and `callUpstreamTool` in `proxy.go`).
- **A sign-in ends** early with a sign-out, a newer sign-in, a pause, a change of the server, the end of the service, or
  after 5 minutes. Its port closes at once, and MCPScope saves nothing that comes later (`internal/oauth/login.go`).

## 7. The app

In `macos/Sources/`, `MCPScopeCore` runs `mcpscope` and reads the events, and `MCPScopeUI` has the store and all views.
`MCPScopeApp` has the icon, the panel and the windows. The files below without a folder are there.

- **One store.** `AppDelegate.swift` makes one `AppStore` for all windows. A view must never keep a copy of the state.
- **The store stays current** (`MCPScopeUI/Store/AppStore.swift`). It reads the status 100 ms after a change, and drops
  an answer with an older revision. Without events it reads every 15 seconds, or every 60 seconds if nothing is open.
- **`mcpscope events` ends with the app,** also after a crash: its input closes then (`MCPScopeCore/EventStream.swift`).
- **The panel** is an `NSPanel` that takes the keyboard but does not activate the app (`PanelController.swift`).
- **The windows** exist only while they are open (`WindowController.swift`), and so do the Dock icon and the menu bar of
  the app. When the last one closes, the app that you used before gets the keyboard (`WindowActivator.swift`).
- **Links** (`mcpscope://show/…`) must never change anything: any web page can use one (`MCPScopeUI/Store/Route.swift`).

## 8. When the panel closes

The panel closes when a menu would close. `macos/Sources/MCPScopeApp/ClosingRules.swift` has the rules:

| `Reason` | What closes the panel | Why the rule is like this |
| --- | --- | --- |
| `clickOutside` | a click in another app, in the menu bar or in a window of MCPScope | A global monitor sees the clicks in other apps. Unlike a monitor for keys, it needs no permission. In a window of MCPScope, a right click or a click on a window button moves no focus. An open menu of the panel keeps a click for itself, so the rule looks when the menu ends |
| `escape` | Escape | The content comes first: Escape can clear the search or close a popover. macOS 27 would close the panel before that, so the window gets the key directly |
| `icon` | a click on the icon | The monitor sees this click before the icon does. If the rule closed the panel then, the icon would open it again. So the icon itself closes the panel (`iconPressed` in `PanelController.swift`). The rule closes it only after 300 ms, for a click that the icon never hears of, for example when a menu bar tool has put another icon in its place. In a session of macOS 27 (see `menuBar`) the icon hears nothing of the click, so the rule does not wait |
| `focusLost` | the panel loses the keyboard | The next window is known only after the event, so the rule looks a moment later. A popover and the AutoFill list belong to the panel: they lie above normal windows |
| `appSwitch`, `spaceChange` | another app or another Space | Both can change without a click |
| `screenChange` | a screen that comes, goes or changes | macOS sends the same message when only the Dock or the menu bar hides. So the rule compares the frames of the screens |
| `menuBar` | the end of a session of macOS 27 | macOS 27 runs a session while the icon has a window open, and it can end the session itself (`MenuBarSession.swift`) |
| `program` | the app itself | It opens a window, or asks a question before it quits |

## 9. How the service starts

- **The app** looks at the socket when it starts. If nobody answers and no service is installed, it runs
  `mcpscope serve` as its child, and stops this service when it quits (`macos/Sources/MCPScopeApp/DaemonManager.swift`).
  Before it quits, the app writes the changes that still wait. When one of them fails, the app stays and says why. A logout
  or a shutdown waits at most five seconds for that, and the next start names what is missing (`AppDelegate.swift`).
- **On a Mac,** `mcpscope service install` writes `~/Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist`. launchd
  starts the service at login, and again when it ends. The settings of the app have a switch that does the same.
- **On Linux,** it writes `~/.config/systemd/user/dev.brandonwie.mcpscope.daemon.service`. systemd starts the service at
  login, and again 2 seconds after it ends. Without systemd it refuses, and your own script must run `mcpscope serve`.
- **Both files** give the service the `PATH` of your shell, because it starts local servers with `npx` or `uvx`
  (`renderPlist`, `renderUnit` and `pathForService` in `cmd/mcpscope/service.go`).
- **The service listens** only on the loopback address (`127.0.0.1`, `::1` or `localhost`), which no other computer can
  reach. It does not start if another service answers on the socket (`Start` in `internal/daemon/daemon.go`).

**Never run `mcpscope service install`, `restart` or `uninstall` for a test.** Each user has only one installed service,
also with another `HOME`, and `keepAway` in `cmd/mcpscope/service.go` protects only one that is already there. Go tests
replace the calls to `launchctl` and `systemctl`.

## 10. Build and test

You need Go 1.24 or newer (`go.mod`), and for the app macOS 14 and Swift 5.10 or newer (`macos/Package.swift`). CI runs
the Go steps on Linux and macOS, and the others on macOS 15 and 26 (`.github/workflows/ci.yml`).

```sh
go vet ./... && go test -race -count=1 -timeout 30m ./...   # internal/migrate can need more than the 10 minutes of Go
bash scripts/build-app.sh             # makes build/mcpscope and build/MCPScope.app
cd macos && swift build --product mcpscope-swift-smoke
MCPSCOPE_BIN="$PWD/../build/mcpscope" "$(swift build --show-bin-path)/mcpscope-swift-smoke"
swift run mcpscope-snapshots /tmp/screens   # draws each screen. Your terminal needs the permission to record it
```

- **The smoke test** decodes the JSON of the real command, and runs the store against a real service in its own folder.
- **Without Xcode,** `swift build` fails with the macOS 27 SDK. Set `SDKROOT` to an older one. `build-app.sh` does it.
- **To try a build,** start each command with `env -i HOME=/tmp/try PATH="$PATH" build/mcpscope`. `mcpscope` alone is
  the installed tool, and variables such as `CODEX_HOME` lead to your real settings. Run `init --empty`, set `base_url`
  in `/tmp/try/.mcpscope/manifest.json` to a free port, and run `serve`. The folder needs a short path (section 4).
- **To try a build of the app,** also set `MCPSCOPE_STATE_DIR` to `/tmp/try/.mcpscope` and `MCPSCOPE_MANIFEST` to the
  settings in it, because the app does not follow `HOME`. Then start `build/MCPScope.app/Contents/MacOS/MCPScopeApp`.
- **An app can be older than the command.** So never rename or remove a field of `mcpscope status --json`, only add one.
- **The code has older names:** `daemon` = service, `kill` = pause, `vendor` = agent, `adopt` = connect a repository,
  `shadow` = read only, `doctor` = health, `render` = rewrite config files, `tier 2` = cache read-only tool results.
