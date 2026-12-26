# Changes

## Unreleased

- Set a server default for this computer in **Overview** or with `mcpscope default linear on`.
  Existing repository switches keep their values. Choose **Use Mac Default** or run
  `mcpscope toggle web-app linear inherit` to clear an override.
- Turn servers on or off directly on a repository page, including the first server in a new repository.
  A temporary pause preserves both defaults and overrides.
- Connecting a repository preserves a disabled server over an enabled computer default when no
  selected agent uses it. The preview explains which servers will stay off.
- Search the menu bar by branch or worktree folder. When results match equally, Return now uses the open repository.
- See which worktrees share switches and review separate switches for one checkout. The status JSON now
  includes an optional `owner` on each worktree.

## 0.4.0

### New

- **Mac app.** Open the window to connect a repository, manage servers, check Health or restore a backup.
  The menu bar panel has one searchable list of switches. Its first line shows what needs attention.
  Quit waits for pending changes. At logout or shutdown the app reports unfinished changes the next time it opens.
- **Everyday commands.** In a repository, try `mcpscope on linear`. There are also `off`, `pause`, `resume`, `login`,
  `logout`, `open`, `activity`, `agents`, `add` and `remove`. For tab completion, see `mcpscope help completion`.
- **Live updates.** The panel, window and terminal follow the same service. Scripts can use `mcpscope events`.
  New worktrees get config files automatically. Agent sessions can continue after `mcpscope service restart`.
- **Servers.** Remote servers that need no sign-in work automatically. Use `mcpscope disallow` to revoke permission
  for the service to run a local server. If a Live server has no gateway, choose **In New Sessions**.
- **Health.** The panel and `mcpscope status` warn about missing or edited config files, Codex conflicts, servers
  disabled in T3 Code and access tokens visible to Git. Review a repair with **Show Details** before you copy it.
  To let Codex use repository settings, choose **Let Codex Use It…** or run `mcpscope trust`.
- **Recovery.** Disconnecting makes a backup. A clean disconnect or a change of agents returns servers that
  MCPScope replaced. After an interruption, run `mcpscope doctor`. Reconnecting or disconnecting with `--clean`
  checks the unfinished change in that repository first.
- **Backups.** `mcpscope restore --last` skips restores and copies of lost servers. If the order is unclear, use an ID.
  `mcpscope backups delete --older-than 30d` now previews deletion. Add `--confirm delete` to delete for good.
  The app names what you could lose. In the terminal, deleting a protected backup requires its ID and `--confirm lost`.

### Different for scripts

- Use `--json` for scripts. Text output changed. `mcpscope version` has several lines and `--version` has one.
- Usage errors exit with 2, including extra arguments, empty names or values and gaps such as `--vendors claude,`.
  In 0.3, `render --repo ""` meant every repository and `add-repo ""` meant the current folder.
- `render --repo` and `cache clear --server` now exit with 1 for unknown names. Other failures include `doctor`
  without the service, `audit` with damaged settings or a missing folder, and `add-repo` for a read-only connection.
- A switch can be saved even on exit 1. Check `outdated` for config files, `problem` for the service and `still_runs`
  after `disallow`. A stopped `render` can report `error` alongside completed actions.
- Look up `doctor` checks by `name`. Both `status --json` and `doctor --json` report damaged settings.
  A failed `verify` can return a `FAILED` report with no vendor checks. Some errors occur before a report exists.
- `add-repo` makes a backup. With `--from-config` it skips disabled or incomplete entries and reports what it skipped.
  Connect the root of a Git working tree. For a bare repository, choose the worktree that MCPScope suggests.
- `vault set-header` requires `--confirm sign-in` to replace a sign-in. It rejects blank keys and a lone `Bearer`.
  `broker logout` exits with 1 for a stored key and keeps it. Remove it with `vault clear-headers`.
- `service install` fails if the service does not answer, another setup is running or the settings are damaged.
  `init --force` keeps damaged settings in a dated file. It cannot overwrite settings from a newer version.

### Repaired

- `restore` used to replace whole files, losing later changes. It now undoes one change, even with a 0.3 backup.
  If MCPScope detects an edit during a write, it retries with your text or reports which file blocked it.
- Connecting repositories with the same folder name could replace one connection. Folders with `#`, accents or
  Korean letters now work. Connecting one worktree avoids hiding your own files in another.
- A clean disconnect could delete your own servers from `.mcp.json`. If Git replaces an ignored file, `doctor`
  tells you how to recover servers MCPScope recorded. Check its warning before publishing an npm package.
- A same-name command in Codex could stop it from starting. Check `mcpscope status` for the repair.
  A repository switch can now override a global “off” in Codex.
- `scan` and `audit` hide more keys in arguments and URL parameters. A key in a URL path can still appear.
- Signing out, pausing, changing or removing a server cancels a pending browser sign-in. A late reply could
  bring the old account back. Sign-in requests check the issuer and reject redirects during code exchange.
- Long requests can report progress. Cancelling asks the server to stop. If a write was interrupted, check
  whether it worked before repeating it. Answers larger than 16 MB ask you to request less data.
- A slow server could delay a new chat for a minute. The service now waits up to six seconds for an initial list
  and can use the last complete list it has in memory. It retries after a network outage.
- Live searches now read beyond the first page and report incomplete lists. `verify` checks the server directly
  and fails on an incomplete list. Cached read-only results stay separate by account and expire when tools change.
- Local servers now get expanded environment variables. A missing value is an error. The installed service on
  macOS can find programs such as `npx` and `uvx` on your shell's search path.

### From 0.3 to 0.4

[Rebuild and restart the service](README.md#update). Your settings, sign-ins, keys, switches and pauses stay.
Run `mcpscope status` to check for an older service and `mcpscope doctor` to find files that need attention.

Before going back to 0.3, rename or remove servers and repositories whose names contain words such as
`api-key` or `secret`, or 0.3 may refuse to save changes.

Also take out each local server that gets a key as `Bearer ${NAME}` or `${NAME:-default}`, with
`mcpscope remove <server>`. 0.3 takes that for a key in plain text, and then its service does not start.
