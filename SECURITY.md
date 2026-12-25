# Security

MCPScope stands between your coding agents and your MCP servers, and it keeps the
sign-ins for those servers. This page says what it stores, opens, runs and changes,
so that you can decide whether to trust it.

## What it stores

Everything is in `~/.mcpscope/` (or the folder that `MCPSCOPE_HOME` names). Folders
are `0700` and files are `0600`: only your user can read them.

| Path | Holds |
| --- | --- |
| `manifest.json` | Servers, repositories and switches. Text that looks like a password or key is refused here |
| `vault/tokens.enc` | OAuth tokens, and the header values that you gave to the vault. Encrypted with AES-256-GCM |
| `vault/vault.key` | The key for that file |
| `run/local.token` | The password that your agents send to the local port |
| `backups/` | Config files as they were before a change. If an old config held an API key, its backup holds it too |
| `state/receipts/` | What MCPScope wrote into which file, and a copy of your own servers in these files, also with a key that is in such an entry |
| `logs/` | Messages of the service and the error output of local servers that it started |

The key lies next to the encrypted file. That protects a stray copy of
`tokens.enc`, for example in a sync folder. It does not protect you from another
program that runs as your user, because that program can read both files. The macOS
Keychain is not used.

A token belongs to one server name and one address. If the address of a server
changes, its old token is not sent to the new address.

Recent requests (time, server, method, tool name, duration, error text) are kept in
memory, the last 100 only. Arguments are not part of that list. Cached answers are
in memory too. Both are gone when the service stops.

## What it opens

| Where | For | Checks |
| --- | --- | --- |
| Unix socket `run/mcpscope.sock`, `0600` | All control: switches, sign-in, status | Only your user can open it |
| `127.0.0.1:8787` | The requests of your agents | Every request needs the local password and a loopback `Host`. A request with a browser `Origin` is refused. No control command exists here |
| A port on the loopback address during a sign-in | The browser's way back | One use, random `state`, PKCE (S256), closed after five minutes at the latest |

The service refuses to listen on any other address. `GET /healthz` answers without
the password and tells the version and a random instance number.

## What it connects to

- the MCP servers that you add, and the sign-in servers that they name;
- your own `ssh`, only for `mcpscope broker login <server> --ssh <host>`.

There is no telemetry, no update check and no MCPScope account.

## What it runs

- **Local servers, started by the agent.** The agent runs `mcpscope stdio-shim`, which
  runs the command from your config, in the agent's folder and environment.
- **Local servers, started by the service.** Only after you approve that server in the
  app or with `--approve-stdio`. The approval is stored with the server in
  `manifest.json`. A later edit of the command in that file keeps the approval, so
  treat the file like a script.
- `git` to read facts about a repository, `launchctl` or `systemctl --user` to manage
  the background service, and `open` or `xdg-open` to show a sign-in page.

## What it changes, and how to undo it

- **In a connected repository:** `.mcp.json`, `.codex/config.toml`,
  `.agents/plugins/mcpscope-repo/` or `.opencode/opencode.json`, depending on your
  agents. These files hold the local password. They are `0600` and are listed in
  `.git/info/exclude`, so Git does not add them. A line there also hides
  `.mcpscope-*.tmp`, the files that are not finished yet. A file that Git tracks is left
  alone, and so is one that is also the global config of an agent.
- **In your home folder:** the global configs of your agents, only when you import
  servers and ask to remove the old entries, when you choose your private
  `~/.claude.json` for a repository whose `.mcp.json` Git tracks, or when you let Codex
  use the settings of a repository with `mcpscope trust`.

Connecting and importing make a backup first. `mcpscope restore <backup-id>` takes that
change back, and what you or an agent wrote since then stays, also what came while
MCPScope was at work. When somebody stops a change in the middle, the next one in that
repository takes it back first, or it names what is gone and the backup that has it.

Git replaces and deletes a file that it ignores without a question. A pull, a checkout or
the end of a worktree is enough. So when you have servers of your own in one of these
files, `mcpscope adopt` tells you. If Git takes them away, MCPScope puts a copy into a
backup, `mcpscope render`, `doctor` and `audit` name them, and
`mcpscope restore <backup-id>` puts them back.

## What it cannot do for you

- It passes on what a server answers. It does not judge tools or their results, so
  connect only servers that you trust.
- A server says itself which of its tools only read. MCPScope uses that for caching,
  never as a permission.
- Pausing a server stops its tools for your agents. It does not sign you out at the
  provider.
- The Mac app is built and signed on your own Mac. It is not notarized by Apple.

## Remove it

```bash
mcpscope service uninstall              # stop the background service
mcpscope remove-repo --clean <repo>     # once for each connected repository
rm -rf ~/.mcpscope ~/.local/bin/mcpscope /Applications/MCPScope.app
```

Then remove MCPScope from the connected apps of each provider, so that its tokens stop
working there too.

## Versions and reports

Fixes go to the newest version on `main`. Please report a problem in private: open the
**Security** tab of the GitHub repository and choose **Report a vulnerability**. If that
button is missing, open an issue that only asks for a private channel, without details.
