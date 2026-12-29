# Security

MCPScope stands between your coding agents and your MCP servers, and it keeps the
sign-ins for those servers. This page says what it reads, stores, opens, runs and
changes, so that you can decide whether to trust it.

## What it stores

By default, MCPScope stores its data under `~/.mcpscope/`. Set `MCPSCOPE_HOME` to change
that location. The Mac app keeps view preferences separately. MCPScope creates private
folders with mode `0700` and removes group and other access from existing state folders
where it can. It leaves your home folder and folders behind symbolic links alone.

| Path | Holds |
| --- | --- |
| `manifest.json` | Servers, repositories and switches in plain text. Keep passwords and keys out of this file |
| `vault/tokens.enc` | Your sign-ins, and the keys that you gave to the vault. Encrypted with AES-256-GCM |
| `vault/vault.key` | The key for that file |
| `run/local.token` | The access token of MCPScope, which your agents send to the local port |
| `state/` | Paused servers, refused sign-ins, which servers need no sign-in (with a fingerprint of the address), and notes on the config files that MCPScope wrote. Some notes hold a copy of your own entries, with any key in them |
| `backups/` | Settings and config files from before a change, with any key in them. Some also have a copy of `tokens.enc` (an import, its restore, the move from version 0.2, which also copies `vault.key`) or the stored key of a removed server. They stay until you delete them (`mcpscope backups delete <backup-id>`) |
| `logs/` | Messages of the service and the error output of local servers that it started |

MCPScope checks known names and formats for keys. It can miss a key in a URL path,
in an ordinary-looking variable or after a short flag such as `-k` or `-p`. Check the
manifest and any output you plan to share.

The key lies next to the encrypted file. That protects a stray copy of
`tokens.enc`, for example in a sync folder. It does not protect you from another
program that runs as your user. The macOS Keychain is not used. A sign-in that you end
stays in the older copies in `backups/`.

A sign-in or a key in the vault belongs to one server name and one address. If the
address changes, MCPScope does not send it there. A header with `${NAME}` that you write
into `manifest.json` has no such check: the service fills it in from its environment.
You give a key in a hidden field, on standard input or in an environment variable, never
as an argument.

To find your servers, MCPScope reads the global configs of Claude Code, Codex,
Antigravity, Cursor, VS Code and Claude Desktop. The app does this by itself, from its
first start. MCPScope also reads the config files for agents in the repositories that you
connect or let it look at. It reads the settings of T3 Code only to see which servers T3
Code turns off or has itself. All these files can hold keys. An import copies keys into
the vault only when you choose that (`--vault-headers`, or **Also store the keys** in the
app). The old file keeps them, unless you let MCPScope remove the old entry.

Recent requests (time, server, repository, method, tool name, duration, error text, but
no arguments) are in memory only: the last 100 in the service and the last 500 in the
app. Cached answers are in memory too.

## What it opens

| Where | For | Checks |
| --- | --- | --- |
| Unix socket `run/mcpscope.sock`, `0600` | All control: switches, sign-in, status. Also a live stream of changes and requests | Only your user can open it |
| `127.0.0.1:8787` | The requests of your agents | Each needs the access token and a loopback `Host`. One with a browser `Origin` is refused. No control command exists here |
| A port on the loopback address during a sign-in | The browser's way back | One use, random `state`, PKCE (S256), closed when the sign-in ends, after five minutes at the latest |
| `mcpscope://` links | A page of the Mac app | Any web page can open one. It changes nothing |

`GET /healthz` on port 8787 needs no access token, but it also refuses another `Host` and a
browser `Origin`. It tells the version, the commit, a random instance number and a counter of
changes. `base_url` in `manifest.json` can set another port, but the service listens only on
`127.0.0.1`, `localhost` or `::1`.

One access token opens the servers of all repositories. To replace it in the default
setup, run `openssl rand -hex 32 > ~/.mcpscope/run/local.token` and then `mcpscope render`.
A successful rewrite asks the running service to load the new token immediately. Check
`mcpscope status` and restart your agent sessions. Deleting the file alone lets the
service put the old token back.

The config files that MCPScope writes into a repository have this token. It hides them with
lines in `.git/info/exclude`, which only Git reads. `npm publish` does not, and a public package
would take the token along, when `package.json` has no list `files` and no `.npmignore` or
`.gitignore` names these files. The connect, `mcpscope doctor` and `mcpscope audit` say so. Other
programs that copy a whole folder, such as `docker build`, have rules of their own.

MCPScope adds `.gitignore` files to its private state folders. If you keep dotfiles in Git,
check what Git tracks before you commit. Ignore rules cannot hide files already tracked.

## What it connects to

The service contacts your MCP servers at startup, to learn about changes and to retry
failed requests. The pauses between retries grow to about ten minutes. A server can
ask for a longer pause with `Retry-After`, up to one hour. To check whether a server
requires a sign-in, the service can contact it without your sign-in. It still sends
headers configured in `manifest.json`.

During sign-in, discovery can follow up to three HTTPS redirects. It refuses redirects
to this computer. MCPScope checks the issuer and rejects a mismatched or duplicate
`iss` in the browser response. It requires `iss` if the provider promised to send it.
Registration, code exchange and renewal do not follow redirects. Signing out, pausing,
changing or removing the server also ends a pending sign-in.

Only `mcpscope login <server> --ssh <host>` and its `broker login` form use your SSH client.
There is no telemetry, no update check and no MCPScope account.

## What it runs

- **Local servers started by the agent.** By default the agent runs `mcpscope stdio-shim`,
  which starts the command in the agent's folder and environment. With `stdio_mode` set
  to `direct`, the agent runs the command itself outside **Live** sessions. A pause cannot
  stop these copies. Turn the server off in those repositories and end existing chats.
- **Local servers started by the service.** **Live** and `stdio_mode` set to `daemon_managed`
  require your approval. To allow **Live**, use the app or
  `mcpscope toggle <repo> <server> on --exposure gateway --approve-stdio`.
  Approval applies to the server across repositories and survives changes to its command.
  Treat `manifest.json` like a script. `mcpscope disallow <server>` revokes approval.
  The service runs the command in the worktree with configured variables and a limited
  set of its own. If its `PATH` has only system folders, it asks your login shell for one.
- `git` to read facts about a repository, your login shell to read its `PATH`,
  `launchctl` or `systemctl --user` to manage the background service, `/usr/sbin/lsof`
  on macOS or `ss` on Linux to identify a program using the service port,
  `sh` to end a service that hangs when you quit the app, `stty` to hide a key you type,
  and `open` or `xdg-open` to show a sign-in page or the app.

## What it changes, and how to undo it

**In a connected repository and its worktrees**, MCPScope writes `.mcp.json`,
`.codex/config.toml`, `.agents/plugins/mcpscope-repo/` or `.opencode/opencode.json`,
depending on the agents you choose. It also writes files for new worktrees. Config
files can hold the access token. MCPScope writes them with mode `0600`.

- MCPScope lists these paths and `.mcpscope-*.tmp` in `.git/info/exclude`. It asks Git
  whether a file is tracked or still visible, including `~/.claude.json` behind a link.
  It skips those files and avoids hiding your own files in other worktrees.
- If `.git/info` or its `exclude` file points outside the Git folder, MCPScope gives you
  the ignore lines to add yourself. It rejects a folder that points into another
  repository's Git directory without a valid worktree connection.
- A rule such as `!.mcp.json` or `git add -f` can expose the token. Check `git status`,
  including in new worktrees. Review `mcpscope status` for repair advice.
  Commit the removal after `git rm --cached`. If a commit ever
  contained the token, [replace it](#what-it-opens).

**In your home folder**, the Mac installer links `~/.local/bin/mcpscope`. An installed
service starts at login and restarts when it exits. Its file is
`~/Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist` on macOS or
`~/.config/systemd/user/dev.brandonwie.mcpscope.daemon.service` on Linux. Without an
installed service the Mac app can run one until you quit.

- **Global** lets the selected agents use a server in any folder, including folders you have never connected.
  For a local server this lets an agent start the command there. Review the command, account and profiles first.
  Each personal HTTP entry gets a bearer limited to one Global server. Turning Global off or changing agents
  invalidates that bearer. The manifest stores only its digest. While Global is on, MCPScope keeps any personal
  entry you agreed to replace in a private file in `state/global/`. That entry and the backups can include
  unencrypted personal settings. Protect them as you would the original files.
- Removing global copies changes the settings of Claude Code, Codex and Antigravity.
  With `--claude-local-fallback`, Claude Code uses `~/.claude.json` for the repository.
  That file then holds the access token too.
- `mcpscope trust` changes Codex's global settings. Codex then uses **all** settings
  in the repository's `.codex` folder. Disconnecting does not undo trust.

**To undo one change**, choose its ID with `mcpscope backups` and run
`mcpscope restore <backup-id>`. Later edits stay. Deleted sign-ins do not come back.
`--last` selects the newest change with a backup, skipping restores and copies of lost
servers. To undo a restore, use the ID it prints. A restore that changes nothing
makes no backup.

- After an interruption, check `mcpscope doctor` or `mcpscope status`. The next
  connection or clean disconnect in that repository tries to recover the change.
  Keep the named backup until recovery succeeds. For damaged settings, `init --force`
  keeps a dated copy beside the manifest instead of a restorable backup.
- Disconnecting with `--clean` or dropping an agent brings back the servers MCPScope
  replaced. An entry you edited that still points to MCPScope can be removed too.
  The report names it and the backup keeps it. Check any lines listed for a token
  left behind. Without `--clean`, entries can stay and the report warns if Git sees the token.
- Git can replace ignored files during a checkout. MCPScope can recover servers it
  recorded before the file went away. It also saves copies when files will stay
  hidden after a disconnect or an agent change. Run `mcpscope doctor` for the IDs.
- Review `mcpscope backups` before deleting anything. The suggested commands keep your
  `--state-dir` if you chose another folder. `mcpscope backups delete --older-than 30d`
  previews what would go. Add `--confirm delete` to delete for good. MCPScope names what it knows is
  only in a backup. It keeps those backups and any it cannot check.
  If you accept the loss, name the backup with `mcpscope backups delete <backup-id> --confirm lost`.
  This permanently deletes the backup, even when MCPScope cannot verify another copy.

## What it cannot do for you

- It passes on what a server answers. It does not judge tools or their results, so
  connect only servers that you trust.
- A server says itself which of its tools only read. MCPScope uses that for caching,
  never as a permission.
- Pausing, signing out and removing a server work only on this computer. To end the
  access at the provider, remove MCPScope from the connected apps there.
- The Mac app is built and signed on your own Mac. It is not notarized by Apple.

## Remove it

Follow the [removal steps](README.md#remove-mcpscope). Restore trust changes and any
global entries you need before deleting the backups. Check for access tokens in files
MCPScope could not clean. Remove the app from the folder where you installed it.
On macOS, `defaults delete dev.brandonwie.mcpscope` clears the app's preferences.

If you had version 0.2, also delete `~/.config/mcpscope` and `~/.local/state/mcpscope`,
because its sign-ins are still there. At the end, remove MCPScope from the connected apps
of each provider.

## Versions and reports

Fixes go to the newest version on `main`. Please report a problem in private: open the
**Security and quality** tab of the GitHub repository and choose **Report a
vulnerability**. If that button is missing, open an issue that only asks for a private
channel, without details.
