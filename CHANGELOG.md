# Changes

## 0.4.0

### New

- **A window.** The app now has a window, with a page for each repository and the pages Overview, Servers, Activity,
  Connect, Health and Backups. In the settings, you can let MCPScope open at login.
- **A new panel in the menu bar.** It is one list in place of four tabs. The first line says that everything works, or
  names the problem next to a button that repairs it or shows the details. Each repository has switches for its servers.
  Type a name to find a server. The icon shows when something needs you, and has no number any more.
- **Short commands for every day:** `on`, `off`, `pause`, `resume`, `login`, `logout`, `open`, `activity`, `agents`,
  `add` and `remove`. In a repository, `mcpscope on linear` is enough. For the Tab key, see `mcpscope help completion`.
- **One state.** The panel, the window and the terminal show each change at once. `mcpscope events` prints it too.
- **Servers.** Add or remove a server in the window or in the terminal. Remote servers that need no sign-in work now.
- **Agents.** Change which agents get the servers of a repository. You do not have to connect it again.
- **Worktrees.** A new worktree has its servers at once. 0.3 looked for new worktrees every 2 seconds.
- **The service.** `mcpscope service restart` is new. Agents go on with their work after it.
- **A way back.** Disconnecting a repository makes a backup too. `mcpscope restore --last` takes back the last change
  with a backup, such as a connection, an import or a removal. A switch has no backup: take it back with `on` or `off`.
- **Reasons.** When a server does not work, you and your agent see why, and the command that repairs it if there is one.
- **Codex and T3 Code.** `mcpscope status` says when Codex does not trust a repository, and when a server is off in T3
  Code. `mcpscope trust` repairs the first.

### Different for scripts

- Every command, flag and JSON field of 0.3 is still there. There are new fields. An empty list is `[]`, never `null`.
- All texts for people are new, so read `--json` in a script. `mcpscope version` has several lines, `--version` has one.
- A wrong use ends with exit code 2, also one argument too many. Every other failure ends with 1, and `--help` with 0.
- These end with 1 now, not with 0: `render --repo` and `cache clear --server` for an unknown name, `doctor` without the
  service, `audit` for damaged settings or a missing folder, and `add-repo` for a repository connected read only.
- `doctor` has new checks: find one by its `name`. For damaged settings, `status --json` and `doctor --json` print JSON.
- `add-repo` makes a backup, and changes nothing when it fails. With `--from-config`, it leaves out a server that has
  variables or headers, or another address or command in MCPScope. A damaged file is an error.
- `adopt` and `add-repo` refuse a folder inside a repository, and want `--confirm worktree` for every worktree. Only
  `adopt` accepts one of a connected repository. A connected repository keeps its agents when you leave out `--vendors`.
- `vault set-header` wants `--confirm sign-in` before a key takes the place of a sign-in.
- `service install` ends with 1 when the service does not answer after the start. It also ends with 1, and changes
  nothing, while the app or `mcpscope serve` runs the service, and when the settings file is damaged.
- A sign-in uses only `https`, except for a server on your computer. MCPScope refuses it when it is for another server.
- The `_comment` in a new `.mcp.json` has a new text, and old files keep theirs. Both start with `mcpscope-generated`.

### Repaired

- The panel stayed open after a click in another app. A busy app lost clicks. An import that had worked showed an error.
- A server of your own in `.mcp.json`, a deleted entry or "Always allow" in Codex stopped all switches of a repository.
- Codex did not start in a repository when `~/.codex/config.toml` had a command for a server of the same name. Now
  MCPScope refuses that, and names the repair: `codex mcp remove <server>`. If 0.3 did it, run this command yourself.
- Disconnecting with `--clean` deleted `.mcp.json`, also with servers of your own in it.
- A second repository with the same folder name took the place of the first one. When you connected several repositories
  at the same time, only one of them stayed connected. Connect a lost one again with `mcpscope adopt <folder>`.
- Git saw the access token of MCPScope in a connected subfolder, and with the rule `!.mcp.json` in `.gitignore`. The
  update repairs only the first. For the second, run `mcpscope adopt <folder> --claude-local-fallback`.
- `scan --json` showed a key after a flag such as `--token`. `scan --json` and `audit` showed a key in an address.
- `verify` said that a server works, and ended with 0, although it was away. The answer came from the cache.
- Local servers got the text `${NAME}` in place of the value of the variable. Only Claude Code put the value there. Now
  the server does not start when the agent or the service that runs it does not have the variable. The error names it.
- The installed service on macOS did not find programs such as `npx` and `uvx`, and took the `python3` of the system.
- A sign-in failed when the provider sent its lifetime as text. It was lost when an agent gave up during its renewal. A
  sign-in that the provider had ended still looked fine.
- A server that was away when the service started did not come back until an agent used it.
- Through the gateway, a search found only the first page of a long tool list, and waited for the slowest server.
- With the cache for read-only tool results on, a question with a very long number could get the answer to another one.

### From 0.3 to 0.4

Build MCPScope again and restart the service, as the README says under "Update". `mcpscope status` says when the service
is still the old one. Your settings, sign-ins, keys, switches and pauses stay. The new service brings the config files
up to date at its first start. Run `mcpscope doctor` once: it names the files that MCPScope may not change, and why.

To go back to 0.3, first take out each local server that gets a key as `Bearer ${NAME}` or `${NAME:-default}`, with
`mcpscope remove <server>`. 0.3 takes that for a key in plain text, and then its service does not start.
