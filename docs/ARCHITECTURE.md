# Architecture of MCPScope 0.4

For installation and everyday use, see the [README](../README.md). The [0.3 design](ARCHITECTURE_V03.md) is historical.
Paths below are relative to the repository or to the last folder named.

## 1. The parts

| Part | Folder | What it owns |
| --- | --- | --- |
| `mcpscope`, the command line tool | `cmd/mcpscope/` | the settings, the config files of agents, the backups and the status |
| `mcpscope serve`, the service | `internal/daemon/` | the requests of agents, pauses, sign-ins, the cache, the revision and the events |
| `mcpscope stdio-shim` | `internal/stdioshim/` | one local server for one session of an agent. The agent starts it |
| MCPScope.app | `macos/Sources/` | the panel, the windows, and a service of its own if no other one runs |

- **The first three are one Go program** with only the standard library. The app has a copy (`scripts/build-app.sh`).
- **The app** reads and changes server settings through the command's JSON interface (`macos/Sources/MCPScopeCore/CLIRunner.swift`).
- **The service has two listeners** (`routes` in `internal/daemon/daemon.go`). The socket has everything below `/api/v1/`,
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
        App->>Tool: mcpscope toggle --json -- web-app notion on
    else In the terminal
        You->>Tool: mcpscope on notion --repo web-app
    end
    Tool->>File: lock, change, save, unlock
    Tool->>Service: POST /api/v1/repos/web-app/servers/notion/enable
    Service->>File: read again
    Service->>Service: the status is different, so revision 41 becomes 42
    Service-->>Agent: notifications/tools/list_changed
    Service-->>App: change, revision 42 (through mcpscope events --json)
    App->>Tool: mcpscope status --json
    Tool-->>App: snapshot of revision 42, which panel and window show
    Service-->>You: mcpscope status and mcpscope events show it in the terminal
```

- **The app** shows a switch at once and runs changes in order. A rejected switch goes back. A saved switch with
  a warning still offers Undo (`macos/Sources/MCPScopeUI/Store/AppStore.swift` and `AppStore+Messages.swift`).
- **The command** normally checks affected files before it turns a server on. After saving, `on`, `off` and `toggle` can report
  `outdated` for files (exit 1) or `problem` for the service (even on success). `disallow` can report `outdated` and
  `still_runs`. A stopped `render` can include `error` alongside actions (`switch.go`, `disallow.go`, `render.go` in `cmd/mcpscope/`).
- **Global** keeps the repository switches intact and records the selected agents in `global.servers`.
  Rendering omits only the covered project entries. The service suspends a fully covered repository grant
  and serves the Global entry at `/mcp/g/<id>` or via `stdio-shim --global`. Personal HTTP entries share
  a per-server bearer that rotates when the selected agents change. The previous grant is cancelled on reload.
  Preview and apply share a planner. Apply checks the reviewed plan under the manifest lock and journals the
  affected personal files, project files, ownership records and manifest. Undo reconciles the original scope
  against the current worktrees (`internal/migrate/global_switch.go`, `internal/migrate/restore_global.go`).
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

- **Status** includes server restrictions in `vendors` and a `broker_id` even for local servers (`internal/status/status.go`).
  In `attention`, `files_old` flags missing or stale files and `file_changed` flags changes to review (`attention.go`).
- **The revision** starts at 1 with the service, and each change adds one. Compare it only within one `instance_id`.
- **An event does not hold the state.** After a `change`, read the status: it is at least as new (`internal/status/`).
- **A slow reader** does not hold up the service. Changes that wait become one, and only the newest 256 requests stay.
- **Silence:** the service sends `: ping` every 15 seconds. After 35 seconds without a line, a reader connects again.
- **Programs** use `mcpscope events --json`. It prints one line for each event, and connects again by itself. When the
  service goes away, it prints one line of a fourth kind, `offline` (`cmd/mcpscope/events.go`).

## 4. The state folder

The default is `~/.mcpscope`. `MCPSCOPE_HOME` moves it, `MCPSCOPE_MANIFEST` moves the settings and `MCPSCOPE_STATE_DIR`
moves the state. `PrivateDir` adds a `.gitignore` containing `*`. `KeepPrivate` removes group and other access from existing
state directories where possible, skipping symlinks and the user's home (`internal/manifest/manifest.go`).

| Path | What it holds | Code |
| --- | --- | --- |
| `manifest.json` | Servers, repositories, agents and switches in plain text. Checks for keys recognize known names and formats | `internal/manifest/manifest.go` |
| `manifest.json.<date>-<time>` | settings that MCPScope could not read. `mcpscope init --force` keeps them here when it starts over. This is no backup, so `mcpscope backups` does not show it | `createManifest` in `cmd/mcpscope/setup.go` |
| `manifest.json.lock`, `service.lock` | nothing. They let only one command at a time change the settings or the installed service | `WithLock` in `internal/manifest/manifest.go` |
| `vault/tokens.enc`, `vault/vault.key`, `vault/vault.lock` | the sign-ins and keys, encrypted with AES-256-GCM, the key that opens them, and a lock. `vault` can be a link to another disk. While that disk is away, the service that runs goes on from memory and saves nothing, and MCPScope does not start it again | `internal/oauth/store.go`, `damage.go`, `canStart` in `cmd/mcpscope/service.go` |
| `run/mcpscope.sock` | the socket of the service. Mode 0600. The path limit is 103 bytes on macOS and 107 on Linux | `internal/daemon/daemon.go`, `internal/manifest/socket.go` |
| `run/local.token` | the access token of the agents | `internal/manifest/manifest.go` |
| `state/global/<digest>.json` | Private file ownership, replaced personal entries, project order and saved Codex tool decisions for one active Global server | `internal/migrate/global_files.go` |
| `state/kills.json` | the servers on pause | `internal/daemon/daemon.go` |
| `state/open.json`, `state/refused.json` | which servers work without a sign-in, and the sign-ins that a server did not accept | `internal/daemon/open.go`, `accounts.go` |
| `state/moved.json` | the proof that the settings of version 0.2 moved, if somebody deletes the backup of the move | `internal/migrate/old_settings.go` |
| `state/receipts/<repository>.json` | what MCPScope wrote into the config files of agents | `internal/renderer/receipts.go` |
| `backups/<id>/` | `receipt.json` lists the original files in `objects/` and folders in `dirs/`. These copies are **not encrypted**. `written` records each planned write. A removed server's keys go in `keys.enc`, encrypted. `servers/` stores servers lost when Git replaced a file, or copies made in advance when a file will stay hidden | `backup.go`, `writes.go`, `remove.go` and `lost.go` in `internal/migrate/` |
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

- Adding a server to the list, `off --remove`, `remove` and another choice of agents can change the
  files. Agents read them only when a session starts (`switch.go`, `remove.go`, `agents.go` in `cmd/mcpscope/`).
- `mcpscope toggle <repository> <server> on --exposure native` gives the agents the server itself, in new sessions.
  `--exposure gateway` works at once. With `native`, Codex sees a server that you turn on only in its next session.
- A local server with the `stdio_mode` `direct` (section 6) has an entry only while it is on. For Codex, the entry stays
  with `enabled = false`: without it, Codex would load a global server of that name (`internal/renderer/toml_edit.go`).
- If your own settings of Codex turn off a server that is on in a repository, and have no key for it, its entry there
  gets and keeps `enabled = true`. Codex reads both files, and that of the repository counts more (`codex_own.go`).

**How MCPScope writes them** (`internal/renderer/`)

- A receipt or an exact match identifies an entry. Normal rewrites leave edited or conflicting entries alone.
  A takeover backs them up first (`shared.go`, `refuse.go`, `internal/migrate/adopt.go`).
- MCPScope asks Git what it tracks and ignores. It avoids hiding another worktree's files and refuses to write through
  an exclude link outside Git's folder. For a shared `.mcp.json`, `--claude-local-fallback` uses `~/.claude.json` or
  `.claude.json` in `CLAUDE_CONFIG_DIR`. Git checks also follow links to that file (`exclude.go`, `attach.go`, `ask_git.go`).
- The service checks for missing, damaged or edited files and tokens exposed to Git. It reports them without rewriting
  an intentional edit (`checkFiles` in `internal/daemon/look_again.go`, `exposed.go` and `way_out.go`).
- A write starts with a temporary file. If an editor saves first, `Again` retries from the new text, up to ten
  attempts in all, including Codex and Antigravity (`renderer.go`, `attach.go`, `shared.go`).
- New worktrees get their first files without the settings lock. The next pass takes the lock, saves receipts and
  reconciles changes (`begin.go`, `internal/daemon/worktree_begin.go`, `internal/daemon/worktree_watcher.go`).

**How MCPScope takes changes back** (`internal/migrate/`)

- `withBackup` covers connections, disconnects, imports, removals, migration, trust, restores and resets of readable
  settings. A change of agents keeps a backup if reversing it would lose work. Switches make none (`change.go`, `agents.go`).
- `Disconnect` with `--clean` and a change of agents call `CleanAgents` in `clean.go`. Replaced servers come back.
  An edited entry still pointing to MCPScope can go too. The report names it. An entry pointing elsewhere stays
  (`disconnect.go`, `replaced.go`, `internal/renderer/changed_entries.go`).
- `put` records the before and after states just before a write. Restore undoes one change and preserves later edits.
  An empty restore leaves no backup. The next connection or clean disconnect checks interrupted writes and can finish
  an interrupted restore (`writes.go`, `restore.go`, `after_stop.go`).
- `backups --json` reports `can_restore`, `why_not`, `later` and `only_copy_of` where applicable. Cleanup checks each
  saved server entry against its current file and newer retained backups by path, entry key and content. It keeps
  unchecked copies and backups needed to finish a restore. `backups delete` previews the selection until `--confirm delete`.
  Only a named deletion can accept the risk with `--confirm lost`.
  `restore --last` skips restores and lost servers (`backups.go` and `restore.go` in `cmd/mcpscope/`).

## 6. What an agent gets

- **An address for each server**, `/mcp/r/<repository>/s/<server>` (`internal/daemon/proxy.go`). It is 404 for a local
  one without `stdio_mode` `daemon_managed`, or a remote one that each agent reaches by itself. The tools keep their
  names. If the server is off or paused, it has no tools, and the error of a call says how to turn it on (`refusal.go`).
- **Remote sessions** share an upstream connection. Each call has its own ID. Progress goes to the agent that requested
  it. Cancellation asks the server to stop that call. A write may already have succeeded (`server_messages.go`, `refusal.go`).
  When a remote or service-managed local server announces changed tools, prompts or resources, the next request gets
  a fresh list (`proxy.go`, `stdio_bridge.go`). The service cannot resume a parked stream or relay a server's question.
- **The gateway**, `/mcp/r/<repository>/gateway`, with three tools: `mcpscope_list`, `mcpscope_search_tools` and
  `mcpscope_call_tool`. A server that you add there works at once, also in a session that runs. The gateway refuses a
  server that the repository gets at its own address (`gateway.go`). A search gives up to 50 tools: `more` says that
  there can be others. For a single server, `matches` gives the count. Search can return a partial list with a warning.
  `verify` needs a complete list. The gateway hides tools that require tasks (`tools.go`, `gateway.go`).
- **Local servers.** `stdio_mode` in `manifest.json` says who starts one. `shim` is the default: `mcpscope stdio-shim`
  starts it for the agent and follows the switches, also without the service (`internal/stdioshim/shim.go`). It waits
  up to five seconds for instructions and capabilities. It can pass on tasks if the server advertises support in time.
  With `direct`, the agent runs it alone. With `daemon_managed`, or behind the gateway, the service runs it,
  once for each repository and worktree (`internal/daemon/stdio_bridge.go`). You must allow that: `toggle` with
  `--exposure gateway --approve-stdio` sets `allow_daemon_stdio`, and `mcpscope disallow <server>` takes it back.
- **Slow servers.** Agents wait up to six seconds for initial lists. A previous complete list can serve later chats
  without another wait. Restarting clears these lists (`quiet.go`, `questions.go` in `internal/daemon/`).
- **Agent sessions** survive a service restart. For OpenCode in T3 Code, the service keeps at most 100 streams open.
  Further streams reconnect after five seconds (`sessions.go`).
- **The cache** has the results of a tool only if you allow it (section 1) and the tool only reads. The server must have
  said so to this account since its last change of tools (`trust` and `onlyReads` in `tools.go`). A call of any other
  tool empties the results of the server (`readTool` and `callUpstreamTool` in `proxy.go`).
- **A pending sign-in** expires after five minutes. Signing out, starting a replacement sign-in, pausing, changing or
  removing the server, or stopping the service closes its port and cancels the pending save (`internal/oauth/login.go`).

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

Use Go 1.24 or newer (`go.mod`). The app needs macOS 14 or newer and Xcode 16 or newer or its Command Line Tools.
CI tests Go on Linux and macOS and the app on macOS 15 and 26 (`macos/Package.swift`, `.github/workflows/ci.yml`).

```sh
go vet ./... && go test -race -count=1 -timeout 30m ./...   # internal/migrate can need more than the 10 minutes of Go
bash scripts/build-app.sh             # makes build/mcpscope and build/MCPScope.app
cd macos && swift build --product mcpscope-swift-smoke
MCPSCOPE_BIN="$PWD/../build/mcpscope" "$(swift build --show-bin-path)/mcpscope-swift-smoke"
swift run mcpscope-snapshots /tmp/screens   # draws each screen. Your terminal needs the permission to record it
```

- **The smoke test** checks the command's JSON and runs the store against an isolated service.
- **Without Xcode**, if the current SDK fails, set `SDKROOT` to a compatible SDK. `build-app.sh` checks this for you.
- **To try a build**, return to the repository root. Use a clean environment with a temporary `HOME`, a short private
  `MCPSCOPE_HOME`, `MCPSCOPE_STATE_DIR` and `MCPSCOPE_MANIFEST`. Run `build/mcpscope init --empty`. Set `broker.base_url`
  in that manifest to a free loopback port before running `build/mcpscope serve`. Use those same paths for the app.
- **An app can be older than the command.** So never rename or remove a field of `mcpscope status --json`, only add one.
- **Older names in the code** include `daemon` (service), `kill` (pause), `vendor` (agent) and `shadow` (read only).
