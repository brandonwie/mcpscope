# Changes

## 0.4.0

### New

- **A window.** The app now has a window, with a page for each repository and the pages Overview, Servers, Activity,
  Connect, Health and Backups. In the settings, you can let MCPScope open at login.
- **A new panel in the menu bar.** It is one list in place of four tabs. The first line names a problem, next to a
  button that helps. Each repository has switches for its servers. Type a name to find one. The icon has no number now.
- **Short commands for every day:** `on`, `off`, `pause`, `resume`, `login`, `logout`, `open`, `activity`, `agents`,
  `add` and `remove`. In a repository, `mcpscope on linear` is enough. For the Tab key, see `mcpscope help completion`.
- **One state.** The panel, the window and the terminal show each change at once. `mcpscope events` prints it too.
- **Servers and agents.** Add or remove a server, or change the agents of a repository, in the window or the terminal.
  Remote servers that need no sign-in work now. `mcpscope disallow` takes back that the service may run a local server.
- **The service.** A new worktree has its servers at once. `mcpscope service restart` is new, and agents go on after it.
- **A way back.** Disconnecting makes a backup too. `mcpscope restore --last` takes back the last change with a backup,
  so not a switch. `mcpscope backups delete` deletes old ones. After a connection that was stopped, run `adopt` again.
- **Reasons.** When a server does not work, you and your agent see why, and the command that repairs it if there is one.
- **Codex and T3 Code.** `mcpscope status` says when Codex does not trust a repository, and when a server is off in T3
  Code. For the first, use `mcpscope trust`, or the button "Let Codex Use It…" in the app.

### Different for scripts

- Every command, flag and JSON field of 0.3 is still there. There are new fields. An empty list is `[]`, never `null`.
- All texts for people are new, so read `--json` in a script. `mcpscope version` has several lines, `--version` has one.
- A wrong use ends with exit code 2, also one argument too many, or an empty name or value. In 0.3, `render --repo ""`
  meant all repositories, and `add-repo ""` the current folder. Every other failure ends with 1, and `--help` with 0.
- These end with 1 now, not with 0: `render --repo` and `cache clear --server` for an unknown name, `doctor` without the
  service, `audit` for damaged settings or a missing folder, and `add-repo` for a repository connected read only.
- `doctor` has new checks: find one by its `name`. For damaged settings, `status --json` and `doctor --json` print JSON.
- `add-repo` makes a backup, and changes nothing when it fails. With `--from-config`, it leaves out a server that has
  variables or headers, or another address or command in MCPScope. A damaged file is an error.
- `adopt` and `add-repo` refuse a folder inside a repository, and want `--confirm worktree` for every worktree. Only
  `adopt` accepts one of a connected repository. A connected repository keeps its agents when you leave out `--vendors`.
- `vault set-header` wants `--confirm sign-in` before a key takes the place of a sign-in, and refuses a blank key.
- `broker logout` ends with 1 for a server with a stored key, and keeps the key. `vault clear-headers` takes it away.
- `service install` ends with 1 when the service does not answer, another one runs, or the settings file is damaged.
- `broker login` refuses a server that offers the sign-in of another address. It accepts `http` only on your computer.

### Repaired

- The panel stayed open after a click in another app. A busy app lost clicks. An import that had worked showed an error.
- A server of your own in `.mcp.json`, a deleted entry or "Always allow" in Codex stopped all switches of a repository.
- `restore` put all settings back as they were, so it lost the repositories that you had connected since, and your later
  changes in the same config files. Now it takes back only its own change, also with a backup of 0.3.
- Codex did not start in a repository when `~/.codex/config.toml` had a command for a server of the same name. Now
  MCPScope refuses that. When that file turned a server off, it stayed off in Codex, and MCPScope showed it as on.
- Git saw the access token of MCPScope in a connected subfolder, and with the rule `!.mcp.json` in `.gitignore`. When
  Codex or Git still has such a problem after the update, `mcpscope status` names the repair.
- Disconnecting with `--clean` deleted `.mcp.json`, also with servers of your own in it. Now they stay. `git switch` can
  still replace the file. `doctor` then says how to get them back, if MCPScope wrote the file after you added them.
- A second repository with the same folder name took the place of the first one. When you connected several repositories
  at the same time, only one of them stayed connected. Connect a lost one again with `mcpscope adopt <folder>`.
- `scan --json` showed a key after a flag such as `--token`. `scan --json` and `audit --json` showed a key in an
  address. Now they hide one in a parameter such as `?key=`, but a key in the path of an address still shows.
- `verify` said that a server works, and ended with 0, although it was away. The answer came from the cache.
- Local servers got the text `${NAME}` in place of its value, except in Claude Code. Now a missing value is an error.
- The installed service on macOS did not find programs such as `npx` and `uvx`, and took the `python3` of the system.
- A sign-in failed when the provider sent its lifetime as text, and got lost when an agent gave up during its renewal.
  One that the provider had ended looked fine. A server that was away at the start stayed away until an agent used it.
- A new chat waited a minute for a server that hangs. Now it soon has the tools that the service read since its start.
- A search over **Live** servers found only the first page of a long tool list. Now it also waits 15 seconds at most.
- With the cache for read-only tool results on, a question with a very long number could get the answer to another one.

### From 0.3 to 0.4

Build MCPScope again and restart the service, as the README says under "Update". `mcpscope status` says when the service
is still the old one. Your settings, sign-ins, keys, switches and pauses stay. The new service brings the config files
up to date at its first start. Run `mcpscope doctor` once: it names the files that MCPScope may not change, and why.

To go back to 0.3, first take out each local server that gets a key as `Bearer ${NAME}` or `${NAME:-default}`, with
`mcpscope remove <server>`. 0.3 takes that for a key in plain text, and then its service does not start.
