# MCPScope

**Standalone, vendor-neutral MCP proxy, OAuth 2.1 coordinator, RAM response cache, and per-repository / linked-worktree manager — shipped as one native macOS menu bar app + zero-dependency Go binary (MIT).**

No external proxy daemon to install. No third-party runtime. Install **one app** (`MCPScope.app`), sign in **once** per remote MCP account, and share that session cleanly across **Claude Code**, **Codex CLI**, **Antigravity (AGY)**, and **OpenCode 2**.

---

## What MCPScope Does

1. **Built-in Standalone Proxy, Live SSE Toggle & Single Sign-In (`mcpscope serve`):**
   - Exposes repo-scoped native Streamable HTTP endpoints (`http://127.0.0.1:8787/mcp/r/<repo>/s/<server>`) protected by a local `Authorization: Bearer` token (`~/.mcpscope/run/local.token`) plus strict loopback `Host`/`Origin` checks, preserving each vendor's native tool names and permission rules.
   - Keeps all control/admin routes (`/api/v1/*`) exclusively on the `0600` Unix domain socket (`~/.mcpscope/run/mcpscope.sock`) — never reachable from TCP or browser tabs.
   - Handles RFC 9728 / RFC 8414 `.well-known` discovery, RFC 7591 Dynamic Client Registration, PKCE `S256` browser login, **singleflight** refresh-token rotation (preventing concurrent-session revocation storms), and AES-256-GCM encrypted local token storage (`~/.mcpscope/vault/tokens.enc`).
   - **Live mid-session add/remove across all 3 vendors (Disjoint Dual-Plane):**
     - **Plane A (Default native per-server):** Always registers repo-scoped entries (`/mcp/r/<repo>/s/<server>`) so `mcpscope toggle` causes zero repo-file churn; toggles push `notifications/tools/list_changed` immediately over Streamable HTTP `GET` SSE and enforce repo grants / persistent global kills (`~/.mcpscope/state/kills.json`) in real time, returning `HTTP 200 OK` with `{"tools": []}` when disabled or awaiting login (avoiding Claude Code `401` OAuth storms and stale `mcp-needs-auth-cache.json` blockers).
     - **Plane B (Permanent 3-tool dynamic gateway `mcpscope`):** Exposes `/mcp/r/<repo>/gateway` (`mcpscope_list`, `mcpscope_search_tools`, `mcpscope_call_tool`) so brand-new mid-session server additions and Codex CLI sessions gain live add/remove with zero restarts and zero git diff — strictly disjoint from Plane A (Plane B rejects calls to native Plane A servers, and `mcpscope_call_tool` never uses `readOnlyHint` as an authorization boundary).
   - **Optional background service (`mcpscope service`):** Run `mcpscope serve` persistently via `launchd` on macOS or a `systemd` user unit on Linux (`dev.brandonwie.mcpscope.daemon`), or let `MCPScope.app` manage it cleanly with automatic handoff.
2. **Built-in Two-Tier RAM-Only Response Cache:**
   - **Tier 1 (Default ON):** Caches `tools/list`, `resources/list`, `resources/templates/list`, and `prompts/list` per `(server, account, protocol, params)` with singleflight coalescing.
   - **Tier 2 (Opt-In Read-Only `tools/call`):** Strictly caches only tools annotated `readOnlyHint: true` (and `destructiveHint != true`), with **Shadow Mode hit telemetry** when off, an automatic **write-invalidation barrier** on any non-read-only call, `X-MCPScope-Cache: bypass`, and memory zeroization on clear/shutdown.
3. **Per-Repository & Linked-Worktree Config Renderer:**
   - Single opinionated home at **`~/.mcpscope/`** (`MCPSCOPE_HOME` override) with zero-secret `$HOME`-relative `manifest.json` (supporting safe secret-store references `secret:/...`, `op://...`, `vault://...`, `${ENV_VAR}` while rejecting raw inline credentials), AES-256-GCM encrypted `vault/`, `0600` UDS `run/mcpscope.sock`, SHA-256 ownership `state/receipts/`, and `backups/`.
   - Reconciles tiny, git-clean **physical** per-repo and linked-worktree configs (zero symlinks, zero `.local/mcpscope/` clutter): Claude Code (`/.mcp.json`, plus opt-in `~/.claude.json` local-project fallback for git-tracked `.mcp.json`), Codex CLI (real `.codex/` dir with structural in-place patching of `/.codex/config.toml` across every worktree), AGY (`/.agents/plugins/mcpscope-repo/`), and OpenCode 2 (`/.opencode/opencode.json`, which overrides same-name servers in your own `opencode.json` without editing it), hidden via root-anchored `<git-common-dir>/info/exclude` instead of mutating `.gitignore`.
   - **Automatic new-worktree propagation:** `mcpscope serve` watches each managed repo's `.git/worktrees` metadata directory (low-overhead, no recursive scans) and automatically attaches `.mcp.json`, `.codex/config.toml`, AGY plugin files, and `.opencode/opencode.json` seconds after any `git worktree add`.
   - **Live local `stdio` MCP control (`mcpscope stdio-shim` + opt-in isolated daemon bridge):**
     - **Default (`stdio_mode: "shim"`):** Client spawns `mcpscope stdio-shim --repo <slug> --server <name> -- <cmd...>` directly inside the client's exact shell environment and working directory, lazily starting the child only when enabled, toggling live via UDS SSE (`notifications/tools/list_changed`), and reaping the full child process group (`-pgid`) on disable/kill/EOF.
     - **Opt-in isolated daemon bridge (`allow_daemon_stdio: true`, for Plane B live mid-session add or `stdio_mode: "daemon_managed"`):** Requires explicit user approval (`--approve-stdio` or UI confirmation card), isolates processes and caches per `(repo, worktree, config_gen)` validated via `X-MCPScope-Worktree`, bounds rotated stderr logs (`256 KiB` × 2), and reaps `-pgid` on revoke or idle expiry.
     - **Escape hatch (`stdio_mode: "direct"`):** Renders the raw command verbatim with zero shim overhead.
4. **Safe Migration (`audit` → `adopt` → `verify` → `restore`):**
   - Never deletes existing configs first and never mutates git-tracked team files.
   - Detects global vs per-repo shadowing by **both server name and canonical upstream URL**.
   - Backs up original files, symlinks (with referents), and manifest into `~/.mcpscope/backups/<id>/`, preserves all unadopted servers verbatim (Slack, local stdio with env, inline-secret servers), rolls back with full error reporting on failure, and proves live routing via `mcpscope verify [--kill-test]`.

---

## Quickstart

```bash
# Run Go unit & E2E tests (with race detector)
nice -n 10 go test -race -p 2 ./...

# Build and install /Applications/MCPScope.app + ~/.local/bin/mcpscope CLI symlink
bash scripts/build-app.sh --install

# Launch MCPScope (auto-starts the built-in daemon and surfaces Zero-TCC global MCP onboarding on first launch)
open /Applications/MCPScope.app
```

On Linux, build the CLI and install the `systemd` user service. Sign-ins stay on each host, so run the sign-in from a computer with a browser:

```bash
go build -o ~/.local/bin/mcpscope ./cmd/mcpscope && mcpscope init --empty && mcpscope service install
mcpscope broker login notion --ssh my-linux-host   # on the computer with the browser
```

When installed by dragging `MCPScope.app` to `/Applications`, first launch automatically runs a read-only Zero-TCC check of your existing global MCP setups (Claude, Codex, AGY, Cursor, VS Code, Claude Desktop) and offers one-click **Install CLI** (`~/.local/bin/mcpscope`, no `sudo`) and **Keep daemon alive** (LaunchAgent) controls inside the menu bar app.

---

## CLI Reference

| Command | Description |
| --- | --- |
| `mcpscope serve [--listen 127.0.0.1:8787]` | Run the built-in standalone proxy, OAuth 2.1, and RAM cache daemon |
| `mcpscope init [--manifest PATH] [--force]` | Create a starter zero-secret manifest |
| `mcpscope import-b3 <b3-manifest.json> [--catalog-only] [--force]` | Read-only import of servers/repos from B3 |
| `mcpscope onboard [--apply] [--plan-sha SHA] [--vault-headers] [--prune-global] [--json]` | Zero-TCC global MCP inventory across Claude/Codex/AGY/Cursor/VS Code/Claude Desktop with reversible backup & encrypted header vaulting |
| `mcpscope vault <set-header\|clear-headers> <server> [header] [--value-stdin\|--from-env VAR]` | Store or clear URL-bound static HTTP headers in `~/.mcpscope/vault/tokens.enc` (zero plaintext in `manifest.json`) |
| `mcpscope scan [--depth N] [--json] <root>...` | Read-only TCC-safe recursive MCP config discovery |
| `mcpscope audit [--repo PATH] [--json]` | Cross-scope global + repo collision & ownership audit |
| `mcpscope adopt [--plan-sha SHA] [--claude-local-fallback] [--takeover-foreign] [--prune-global] [--shadow] [--confirm RISKS] <repo>` | Safe backed-up migration preserving all unadopted servers. It refuses a risky effect (`worktree`, `untrack`, `prune`) until `--confirm` names it; `--dry-run` lists them |
| `mcpscope trust [repo] [--yes] [--json]` | Let Codex use the settings of a repository. Codex ignores the settings of a folder that it does not trust, and other programs that start it do not ask |
| `mcpscope migrate-home [--dry-run] [--json]` | Backed-up migration from legacy `~/.config/mcpscope`, `~/.local/state/mcpscope`, and `.local/mcpscope` into `~/.mcpscope/` |
| `mcpscope restore <backup-id>` | Take one change back: what it did to config files, links and settings goes away, and what you changed since then stays. The report names everything that did not come back. A restore has a backup of its own, so you can take it back too |
| `mcpscope verify [--kill-test] <repo> <server>` | 4-stage live proxy proof + opt-in self-restoring kill-switch falsification |
| `mcpscope render [--repo S] [--dry-run] [--check]` | Reconcile physical per-repo & linked-worktree configs with SHA-256 drift guards |
| `mcpscope toggle <repo> <server> <on\|off> [--exposure native\|gateway] [--approve-stdio]` | Persist per-repo toggle/exposure and apply live via SSE (Plane A), `stdio-shim`, or Plane B gateway with zero repo-file churn |
| `mcpscope stdio-shim --repo R --server S -- <cmd...>` | Client-spawned policy-aware stdio MCP shim preserving exact client CWD/env with live UDS SSE toggling and `-pgid` reaping |
| `mcpscope kill <server> <on\|off>` | Persistent global kill switch (`0` tools, live SSE push, zero git diff) |
| `mcpscope service <status\|install\|uninstall> [--json]` | Inspect, install, or remove the background service: a `launchd` LaunchAgent on macOS, a `systemd` user unit on Linux |
| `mcpscope cache <stats\|clear\|mode --tier2 on\|off>` | Inspect/clear RAM cache or toggle Tier 2 read-only `tools/call` cache |
| `mcpscope broker <status\|login\|logout\|activity> [server]` | Control built-in daemon exclusively over the `0600` Unix domain socket. `login <server> --ssh <host>` signs in the daemon on another host with the local browser |
| `mcpscope doctor [--json]` | Validate manifest, daemon OAuth, drift, Codex worktree trust, and stale caches |

## License

MIT — see [`LICENSE`](LICENSE).
