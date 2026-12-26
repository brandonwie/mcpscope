# Security

MCPScope stands between your coding agents and your MCP servers, and it keeps the
sign-ins for those servers. This page says what it reads, stores, opens, runs and
changes, so that you can decide whether to trust it.

## What it stores

Its own data is in `~/.mcpscope/` (or the folder that `MCPSCOPE_HOME` names), except the
view settings of the Mac app. The folders there are `0700`: only your user can open them.

| Path | Holds |
| --- | --- |
| `manifest.json` | Servers, repositories and switches. Text that looks like a password or key is refused here |
| `vault/tokens.enc` | Your sign-ins, and the keys that you gave to the vault. Encrypted with AES-256-GCM |
| `vault/vault.key` | The key for that file |
| `run/local.token` | The access token of MCPScope, which your agents send to the local port |
| `state/` | Paused servers, refused sign-ins, which servers need no sign-in (with a fingerprint of the address), and notes on the config files that MCPScope wrote. Some notes hold a copy of your own entries, with any key in them |
| `backups/` | Settings and config files from before a change, with any key in them. Some also have a copy of `tokens.enc` (an import, its restore, the move from version 0.2, which also copies `vault.key`) or the stored key of a removed server. They stay until you delete them (`mcpscope backups delete <backup-id>`) |
| `logs/` | Messages of the service and the error output of local servers that it started |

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

One access token opens the servers of all repositories. To replace it, run
`openssl rand -hex 32 > ~/.mcpscope/run/local.token` and then `mcpscope render`, and start
your agent sessions again. If you only delete the file, the service puts the old one back.

The config files that MCPScope writes into a repository have this token. It hides them with
lines in `.git/info/exclude`, which only Git reads. `npm publish` does not, and a public package
would take the token along, when `package.json` has no list `files` and no `.npmignore` or
`.gitignore` names these files. The connect, `mcpscope doctor` and `mcpscope audit` say so. Other
programs that copy a whole folder, such as `docker build`, have rules of their own.

The folders in `~/.mcpscope` have a `.gitignore` that hides them, so `~/.mcpscope` or
`manifest.json` alone can be in a repository with your dotfiles.

## What it connects to

- the MCP servers that you add, and the sign-in servers that they name. The service also
  connects by itself: when it starts, after a failure (with pauses that grow to about ten
  minutes), to hear about changed tools, and to learn whether a remote server needs a
  sign-in. It asks that without your sign-in, but with the headers from `manifest.json`:
  when the server is new, after a sign-out, and when a server that needed none refuses a
  call;
- your own `ssh`, only for `mcpscope login <server> --ssh <host>`.

There is no telemetry, no update check and no MCPScope account.

## What it runs

- **Local servers, started by the agent.** The agent runs `mcpscope stdio-shim`, which
  runs the command from your config, in the agent's folder and environment.
- **Local servers, started by the service.** Only for **Live**, so that sessions that
  already run can use the server, and only after you approve it in the app or with
  `mcpscope toggle <repo> <server> on --exposure gateway --approve-stdio`.
  `mcpscope disallow <server>` takes that back. A later edit of the command in
  `manifest.json` keeps the approval, so treat the file like a script. The command gets
  the `PATH` of the service. If that has only system folders, those of your login shell
  come first.
- `git` to read facts about a repository, your login shell to read its `PATH`,
  `launchctl` or `systemctl --user` to manage the background service, `lsof` or `ss` to
  name another program on its port, `sh` to end a service that hangs when you quit the
  app, `stty` to hide a key that you type, and `open` or `xdg-open` to show a sign-in page
  or the app.

## What it changes, and how to undo it

- **In a connected repository and its worktrees:** `.mcp.json`, `.codex/config.toml`,
  `.agents/plugins/mcpscope-repo/` or `.opencode/opencode.json`, depending on your
  agents. These files hold the access token. They are `0600` and are listed in
  `.git/info/exclude`, with `.mcpscope-*.tmp` for unfinished files, so Git does not add
  them. A file that Git tracks or still sees is left alone, and so is one that is also the
  global config of an agent. If Git sees the token later, `mcpscope status` names the file
  and a command that takes it out. If the token is in a commit, replace it as above.
  Your own entries stay, unless you let MCPScope replace them. Those come back when you
  disconnect with `--clean`. The service also updates these files by itself, for example in
  a new worktree.
- **In your home folder:** the link `~/.local/bin/mcpscope` and, if you turn it on, the
  background service. It starts at each login, and again each time it ends. Without it, the
  Mac app runs the service until you quit the app. The file of the background service is
  `~/Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist`, or on Linux
  `~/.config/systemd/user/dev.brandonwie.mcpscope.daemon.service`. The global configs of
  Claude Code, Codex and Antigravity change only when you ask to remove the old entries,
  when you choose your private `~/.claude.json` for a repository whose `.mcp.json` Git
  tracks or still sees (your private file then holds the access token too), or when you let
  Codex trust a repository with `mcpscope trust`. Codex then uses everything in its `.codex`
  folder.

Connecting, disconnecting, importing, removing, starting over and `mcpscope trust` make a
backup first. `mcpscope backups` lists them with their IDs. `mcpscope restore <backup-id>`,
or `--last` for the last change, takes back only that change and keeps your later work,
also what came while MCPScope was at work. A deleted sign-in does not come back. If
MCPScope cannot read its old settings, starting over makes no backup: it renames the old
file, with any key in it, to `manifest.json.<date>-<time>`. If somebody stops a change in
the middle, the next one in that repository takes it back first, or it names what is gone
and the backup that has it. Until then, `mcpscope status`, `render`, `audit` and `doctor`
name that change and the command that helps. A backup with the only copy of something of
yours goes away only with `mcpscope backups delete <backup-id> --confirm lost`.

Git replaces and deletes a file that it ignores without a question, for example in a pull
or a checkout. So `mcpscope adopt` names each file of yours that Git saw until then. If
your servers go away with such a file, MCPScope puts a copy into a backup,
`mcpscope render`, `doctor` and `audit` name them, and `mcpscope restore <backup-id>` puts
them back. After a disconnect without `--clean` the files stay hidden from Git, so
it makes that copy right away.

`mcpscope backups delete --older-than 30d` leaves a backup that has the only copy of a
server of yours. `mcpscope backups` names those too.

## What it cannot do for you

- It passes on what a server answers. It does not judge tools or their results, so
  connect only servers that you trust.
- A server says itself which of its tools only read. MCPScope uses that for caching,
  never as a permission.
- Pausing, signing out and removing a server work only on this computer. To end the
  access at the provider, remove MCPScope from the connected apps there.
- The Mac app is built and signed on your own Mac. It is not notarized by Apple.

## Remove it

First turn off **Open at login** and quit the Mac app. Take back each `mcpscope trust`.
Then stop the background service, disconnect each repository, and delete the data, the
program and the view settings. Disconnecting puts your own servers back that a connect had
replaced, and it names those that only a backup has, with the command that brings them
back. Do that before you delete the data. The commands are for a Mac with the app in
`/Applications`. On Linux, leave out the last line:

```sh
mcpscope service uninstall
mcpscope remove-repo web-app --clean
mcpscope backups
```

The backups are in `~/.mcpscope` too. So go on when no backup has a server that you still
need, and delete the data, the program and the view settings of the Mac app:

```sh
rm -rf ~/.mcpscope ~/.local/bin/mcpscope /Applications/MCPScope.app
defaults delete dev.brandonwie.mcpscope
```

If you had version 0.2, also delete `~/.config/mcpscope` and `~/.local/state/mcpscope`,
because its sign-ins are still there. At the end, remove MCPScope from the connected apps
of each provider.

## Versions and reports

Fixes go to the newest version on `main`. Please report a problem in private: open the
**Security and quality** tab of the GitHub repository and choose **Report a
vulnerability**. If that button is missing, open an issue that only asks for a private
channel, without details.
