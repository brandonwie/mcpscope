> This page is the history of version 0.3. For version 0.4, read [ARCHITECTURE.md](ARCHITECTURE.md).

# MCPScope v0.3 Architecture — Single Canonical Home, Physical Attachments, and Live Mid-Session Add/Remove

> **Status:** Architecture blueprint synthesized from a 2-wave cross-vendor design council (`GPT-6.3 Astra high` + `Gemini 4 Neon high` + root source audit; `Claude Opus 5.5 xhigh` recorded as `probe_failed` gap due to expired CLI auth) and gated by live on-wire smoke tests against host clients (`Claude Code 2.1.353`, `codex-cli 0.179.0`, `agy 1.6.1`).

---

## 1. Executive Summary & Core Thesis

MCPScope v0.3 pivots from dual repo/central storage modes and next-session-only toggles to an **opinionated, single-home, live-controlled architecture**:

1. **One Canonical Home (`~/.mcpscope/`):** Remove `<repo>/.local/mcpscope/`, `local_stub`, `default_mount`, and `mcpscope mount` completely. All server definitions, encrypted credentials, receipts, backups, and daemon runtime live under `~/.mcpscope/` (overridable via `MCPSCOPE_HOME`).
2. **Physical Thin Repo Attachments (No Symlinks):** Attach repos with tiny, static, SHA-256-tracked regular files (`.mcp.json`, structurally patched `.codex/config.toml` inside a real `.codex/` dir, and physical AGY workspace config) hidden via root-anchored `<git-common-dir>/info/exclude` entries. Because endpoints are permanent, toggles never churn repo files.
3. **Disjoint Native-First Dual-Plane Proxy (True Mid-Session Add & Remove):**
   - **Plane A (Default for assigned servers):** Repo-scoped native per-server endpoints (`/mcp/r/<repo-id>/s/<server>`) preserving native tool schemas, vendor permission wildcards (`mcp__<server>__*`), native resources/prompts, and `/mcp` UI, with live `notifications/tools/list_changed` push and instant daemon-side call blocking.
   - **Plane B (Always-on 3-tool dynamic gateway):** One permanent per-repo endpoint (`/mcp/r/<repo-id>/gateway`, server name `mcpscope`) exposing `mcpscope_list`, `mcpscope_search_tools`, and `mcpscope_call_tool` to activate brand-new mid-session server additions and work around clients that ignore `list_changed` — with a **hard disjointness invariant** blocking Plane B from calling any server already exposed on Plane A.
4. **Dual-Era Streamable HTTP:** Support both **MCP `2025-11-25`** (`Mcp-Session-Id` + `GET` SSE + `DELETE`) and **ratified MCP `2026-07-28`** (stateless `_meta` + `POST subscriptions/listen`) over one shared `sessionHub`.
5. **Client-Spawned `stdio-shim` Default + Isolated Daemon Fallback:** Keep local `stdio` servers in the client's exact worktree CWD, shell environment, and sandbox via `mcpscope stdio-shim` (with live UDS toggle/kill control), using per-`(repo, worktree, config_gen)` daemon-managed stdio bridges only for brand-new mid-session stdio additions via Plane B.

---

## 2. Single Canonical Home (`~/.mcpscope/`)

Removing `.local/mcpscope/` eliminates dual-mode branching across `internal/manifest/manifest.go`, `internal/renderer/renderer.go`, `internal/scanner/scanner.go`, `cmd/mcpscope/main.go`, and `macos/Sources/MCPScopeApp/MenuView.swift`.

### Directory Layout

```text
~/.mcpscope/                           # 0700 (override via MCPSCOPE_HOME)
├── manifest.json                      # 0600 — zero-secret, $HOME-relative declarative SoT (dotfiles-symlinkable)
├── vault/                             # 0700
│   ├── vault.key                      # 0600 — AES-256-GCM key (future Keychain wrapping)
│   └── tokens.enc                     # 0600 — encrypted OAuth 2.1 tokens + vaulted static API-key headers
├── run/                               # 0700
│   ├── mcpscope.sock                  # 0600 — EXCLUSIVE control-plane UDS (/api/v1/*)
│   ├── daemon.pid                     # 0600
│   └── local.token                    # 0600 — Bearer token enforced on loopback TCP /mcp/*
├── state/                             # 0700
│   └── receipts/
│       └── <repo-id>.json             # SHA-256 ownership receipts, worktree map, vendor-specific preservation
├── backups/                           # 0700
│   └── <backup-id>/                   # SHA-256 verified pre-adoption/migration snapshots + transaction journal
└── logs/                              # 0700
    ├── daemon.log                     # bounded, redacted diagnostics
    └── stdio-<server>.log             # isolated stderr drains for managed stdio children
```

### Legacy Migration Contract

- Honor explicit `MCPSCOPE_MANIFEST` and `MCPSCOPE_STATE_DIR` overrides for backward compatibility and isolated tests.
- Provide a single idempotent, journaled, SHA-256-backed migration (`mcpscope migrate-home`) moving `~/.config/mcpscope/manifest.json`, `~/.local/state/mcpscope/*`, and legacy `<repo>/.local/mcpscope/` stubs into `~/.mcpscope/`, removing only hash-verified MCPScope-owned legacy files and preserving unknown user files untouched.

---

## 3. Repository Attachment Strategy (Physical Files, Not Symlinks)

Once endpoints are permanent (toggles mutate daemon state rather than rewriting repo configs), symlinks add failure modes without benefit: Codex CLI `#6646` (overwriting symlinked `config.toml`), whole-`.codex` symlink collisions with `.codex/skills/` (`internal/renderer/renderer.go:225-250`), and out-of-repo symlink rejection under IDE/sandbox/Docker realpath checks.

| Vendor | Attachment Mechanism | Target Path | Worktree & Collision Rules |
| --- | --- | --- | --- |
| **Claude Code** | Small physical JSON file | `<repo>/.mcp.json` (plus external worktrees outside `repoAbs`) | Skip nested `<repo>/.worktrees/*` unless smoke tests prove clean override without duplicate merging. Never mutate a git-tracked `.mcp.json`; offer explicit opt-in `~/.claude.json` `projects[<realpath>].mcpServers` fallback (gated by Smoke Test #3). |
| **Codex CLI** | Real `.codex/` dir + structural in-place TOML table patch | `<wt>/.codex/config.toml` | Never symlink the `.codex/` directory. Replace line-scanning `mergeCodexTOML` with a syntax-preserving structural TOML editor patching only MCPScope-owned `[mcp_servers.*]` tables. Materialize in repo root + every linked worktree via `worktree_watcher.go`. Surface/opt-in repair missing `[projects."<realpath>"] trust_level = "trusted"` rows. |
| **Antigravity (AGY)** | Small physical JSON config | `.agents/plugins/mcpscope-repo/{plugin.json,mcp_config.json}` or `.agents/mcp_config.json` (decided by Smoke Test #3) | Immediately remove `claude.passthrough.json` cross-vendor merge (`internal/renderer/renderer.go:301-312`). Preserve B3 coexistence check (`.agents/plugins/b3-repo-mcp`). Materialize in repo root + linked worktrees. |

### Git Hygiene & Ownership Receipts

- Always write **root-anchored** patterns (`/.mcp.json`, `/.codex/config.toml`, `/.agents/plugins/mcpscope-repo`) to `<git-common-dir>/info/exclude` (fixing un-anchored patterns at `internal/renderer/renderer.go:546-552,788-827`).
- Fail closed on `git ls-files` errors (do not treat git failures as "untracked").
- Ask Git about every file that can get the access token, wherever it is. `~/.claude.json` can be a link into a repository with dotfiles: when Git shares it there, or would show it as a new file, MCPScope does not write into it.
- Never let a private folder of `~/.mcpscope` into a repository: make it with `manifest.PrivateDir`, which puts a `.gitignore` into it. The home folder itself has none, because `manifest.json` can be shared.
- Keep every header plain ASCII. `X-MCPScope-Worktree` has the folder of the agent with `manifest.InHeader`, percent-encoded only where a header cannot hold it; the service also takes the plain form of version 0.4.0.
- Track every rendered file's SHA-256 and pre-image in `~/.mcpscope/state/receipts/<repo-id>.json`; foreign user edits surface as drift conflicts instead of being silently overwritten.
- Note each write of a change in its backup right before it happens (`written`, one line of JSON for each). A rollback and a restore take back what these notes say and nothing else, because the owner and other programs write into the same files, also at the same time. While a file that cannot go back still holds the access token, its line in the exclude file stays too. After a kill, the last line can leave it open whether its write was made: the next change looks at the file before it writes anything itself, and notes the answer. It takes the stopped one back only when nobody worked on its files since then.
- Note in the receipt what a file is about to be before it is written (`next`), so that after a kill the next command knows whose text is in it. Unfinished files are called `.mcpscope-*.tmp`; one line in the exclude file hides them, and every render, clean and restore removes those that a stopped command left.
- Name a stopped change in every command that looks at its folder, with the one command that helps (`UnfinishedChanges` in `internal/migrate/unfinished.go`), until a later change of the same thing replaces it. The next change finishes a stopped restore instead of taking it back, because its owner asked for what was there before.
- Remember the owner's own servers in these files (`passthrough`). Git replaces and deletes an ignored file without a question, and then the next render puts them into a backup of the kind `lost`. No render comes after a disconnect that leaves the files, so that one makes the backup ahead (`ahead`), and doctor and audit name the servers only when they are gone.
- Give a server that a connect replaced back as soon as MCPScope does not answer for it there any more: at a disconnect with removal, for an agent that leaves, and when the server leaves MCPScope (`internal/migrate/replaced.go`). The backup of the connect has it. What cannot come back by itself is named with the command that brings it back.
- An entry that somebody changed stays, also when its server is off. When the agent still starts that server, each render, doctor and the disconnect name it (`starts`).
- Remember the servers that left a Codex file (`had`). Codex can write an answer about one of their tools later ("always allow"), and a table without a command or an address stops Codex in that folder, so the next render takes it out. A table with more than such an answer stays, and `mcpscope doctor` names it.
- Never guess from a look at the disk what MCPScope wrote. An entry is its own only when a receipt has the hash of just this entry, or when it is to the last value what MCPScope writes for the server, the repository and the folder that it names. Leave a file alone when somebody changed something in such an entry, also in one of another repository or worktree, and name it in the report. `--takeover-foreign` writes the entry again.
- Compare two folders by where they lead (`SameFolder`), not by their text. Git, the settings and the receipts each write a path in their own way, and a worktree on another disk can be away.
- One connected folder keeps all worktrees of a common Git folder up to date, also when that one is bare: the first that was connected. A name stays taken while receipts under it belong to another folder. They follow the folder: when it is connected again under another name, that name takes them over.

---

## 4. Onboarding Pre-Existing Setups (First Run)

1. **Zero-TCC Global Inventory (`mcpscope onboard` / first app launch):** Inspect fixed global config paths only (zero recursive `$HOME` scan):
   - `~/.claude.json` (both top-level `mcpServers` and `projects[<path>].mcpServers`)
   - `~/.codex/config.toml` (both `[mcp_servers.*]` and `[projects.<path>]`)
   - `~/.gemini/config/mcp_config.json`, legacy `~/.gemini/antigravity/mcp_config.json`, `~/.gemini/config/plugins/*/mcp_config.json`, plus repo-level `.agents/mcp_config.json` (fixing gaps in `internal/audit/audit.go:133-154,263-306` and `internal/scanner/scanner.go:271-299`)
   - `~/.cursor/mcp.json`, VS Code `User/mcp.json`, Claude Desktop `claude_desktop_config.json`
2. **Deduplication & Credential Classification:**
   - Group HTTP servers by canonical URL + OAuth/account identity; group `stdio` servers by `(command, args, env_ref_fingerprint)`.
   - Classify into `broker` (OAuth 2.1 DCR or static PKCE), `vaulted_header` (opt-in migration of inline HTTP API keys/Bearer tokens into `tokens.enc` via `secret:/mcpscope/headers/<id>`), `vendor_managed` (preserved per-vendor untouched), or `stdio`.
3. **Reversible Transactions:** Require fresh `plan_sha` covering all affected worktrees and global files; snapshot symlink targets AND referents; propagate `Restore` errors via `errors.Join` instead of discarding them (`internal/migrate/adopt.go:390-393`).

---

## 5. Mid-Session Add & Remove — Disjoint Native-First Dual-Plane Architecture

### Why Hybrid Is Mandatory
- No client watches `.mcp.json`, `.codex/config.toml`, or `.agents/` to connect to brand-new servers mid-session.
- Pure aggregated `<server>__<tool>` gateways break native `mcp__<server>__*` permissions, degrade schemas/resources/prompts, and still fail mid-session add on clients that do not refresh `tools/list` on `list_changed`.
- Pure per-server endpoints cannot add a brand-new unassigned server mid-session on any client.

### Two Disjoint Planes Over One Daemon

| Plane | Route | Purpose | Behavior |
| --- | --- | --- | --- |
| **Plane A (Default — Native Per-Server)** | `http://127.0.0.1:8787/mcp/r/<repo-id>/s/<server>` | Everyday assigned repo servers | Native tool names, schemas, `mcp__<server>__*` rules, resources/prompts, `/mcp` visibility. Stays registered when toggled OFF returning `HTTP 200 {"tools":[]}` (zero `401` storms, zero repo file churn). Toggling ON/OFF updates daemon RAM policy immediately and broadcasts `notifications/tools/list_changed`. |
| **Plane B (Permanent Dynamic Gateway)** | `http://127.0.0.1:8787/mcp/r/<repo-id>/gateway` (`mcpscope`) | Brand-new mid-session additions, lazy servers (`exposure: "gateway"`), and clients ignoring `list_changed` | Exposes 3 fixed tools: `mcpscope_list`, `mcpscope_search_tools`, `mcpscope_call_tool` (~400 tokens fixed overhead). Newly added servers become discoverable and callable immediately without restarting any client; optionally promote to Plane A on the next session. |

### Hard Security Invariants
1. **Strict Plane Disjointness:** Any server exposed natively on Plane A for `<repo-id>` MUST be rejected if called through Plane B's `mcpscope_call_tool`, eliminating permission-policy bypass.
2. **Never Trust `readOnlyHint` as Authorization:** Upstream MCP `ToolAnnotations.readOnlyHint` is self-reported and untrusted (`internal/daemon/proxy.go:598-622`). Keep `mcpscope_call_tool` as a single tool gated by native client confirmation + optional manifest-level allow/deny policy (use `readOnlyHint` strictly for Tier 2 RAM caching, never for auto-approving calls).
3. **Instant Server-Side Revocation:** Disabling a server or flipping global Kill Switch atomically increments policy generation, rejects all subsequent `tools/call` requests on both planes with `isError: true` before touching upstream, cancels in-flight upstream requests where supported, and fences cache refills.

### Dual-Era Streamable HTTP Push
Implement one shared `sessionHub` supporting:
- **MCP `2025-11-25`:** Stateful `initialize` + `Mcp-Session-Id` + `GET` SSE push (`notifications/tools/list_changed`, `Last-Event-ID`, bounded coalescing queue, heartbeat comments) + `DELETE` teardown + `404` on unknown and ended sessions. A restart of the service ends no session, because two agents do not recover from that `404` (see 8.1).
- **MCP `2026-07-28` (GA):** Stateless per-request `_meta` (`protocolVersion`, `clientCapabilities`) + `POST subscriptions/listen` (`toolsListChanged: true`) + `notifications/subscriptions/acknowledged`.

---

## 6. Local `stdio` Strategy

1. **Default — Client-Spawned `mcpscope stdio-shim`:**
   - Vendor config invokes `mcpscope stdio-shim --repo <repo-id> --server <id> -- <cmd> [args...]`.
   - Preserves exact client worktree CWD, interactive shell/`direnv`/`mise`/`venv` `PATH`, and vendor sandboxes (e.g., Codex Seatbelt).
   - Subscribes over `~/.mcpscope/run/mcpscope.sock` to `(repo, server)` toggle/kill events: blocks `tools/call`, terminates child process group, and emits stdio `notifications/tools/list_changed` when disabled; lazily respawns on re-enable.
2. **Opt-In / Mid-Session-Add Fallback — `daemon_managed`:**
   - Daemon-supervised `stdio`-to-HTTP bridge used ONLY for brand-new mid-session `stdio` additions via Plane B or explicit user opt-in.
   - **Isolated per `(repo, worktree, config_gen)` by default** (never shared across worktrees unless explicitly marked stateless singleton), with bounded stderr logs, idle reaping, and explicit execution approval on import.
3. **Escape Hatch — `direct`:** Raw unwrapped command for incompatible tools (next-session toggle only).

---

## 7. Mandatory Security & Reliability Hardening Backlog (Confirmed in Code)

| # | Defect Confirmed in `HEAD 8b1de5c` | Source | Fix |
| --- | --- | --- | --- |
| 1 | Admin/mutation routes (`/api/v1/*`) exposed on loopback TCP with zero `Host`/`Origin`/`Authorization` checks; `local_token_file` rendered but never verified | `internal/daemon/daemon.go:236-241,358-374`; `internal/renderer/renderer.go:153-155` | Move `/api/v1/*` exclusively to `0600` UDS; enforce loopback `Host`, reject browser `Origin`, and verify `Authorization: Bearer` on loopback TCP |
| 2 | `cache.GetOrLoad` in-flight refill race + cache keys missing repo/worktree/policy/account generations | `internal/cache/cache.go:109-123,169-265` | Add per-server invalidation epoch fencing and scoped composite cache keys |
| 3 | Hardcoded upstream JSON-RPC ID `1`, full-body buffering, and flat 45s timeout | `internal/daemon/proxy.go:468-533`; `internal/daemon/daemon.go:159` | Atomic monotonic RPC IDs + incremental SSE streaming + operation-specific timeouts |
| 4 | `GET` returns `405` while `initialize` advertises `tools.listChanged: true`; `DELETE` drops nothing | `internal/daemon/proxy.go:54-63,124-126,145-148` | Real `sessionHub` supporting `2025-11-25` GET SSE + `2026-07-28` `subscriptions/listen` + session teardown |
| 5 | `renderCodex` symlinks entire `.codex/` dir; `renderAgy` copies `claude.passthrough.json`; un-anchored `.git/info/exclude` | `internal/renderer/renderer.go:225-250,301-312,546-552,788-827` | Physical `.codex/config.toml` structural patching, strict vendor isolation, root-anchored excludes |
| 6 | `audit.go` / `scanner.go` miss `~/.gemini/config/mcp_config.json` and `.agents/mcp_config.json` | `internal/audit/audit.go:133-154,263-306`; `internal/scanner/scanner.go:271-299` | Add both official AGY config paths |
| 7 | `adopt.go` discards `Restore` rollback errors (`_, _ = Restore(...)`) | `internal/migrate/adopt.go:390-393` | Propagate rollback errors via `errors.Join` and fail loudly if rollback is incomplete |
| 8 | `MCPScope.app` kills its spawned daemon in `applicationWillTerminate` | `macos/Sources/MCPScopeApp/main.swift:54-58,164-166` | Run `mcpscope serve` via a detached macOS `LaunchAgent` |

---

## 8. Live On-Wire Smoke Test Results (Pre-Phase 1 Gate — Executed 2026-12-20)

All tests ran against isolated disposable `/tmp` git repositories, isolated `HOME`/`CLAUDE_CONFIG_DIR`/`CODEX_HOME`, and local mock Go binaries (`smoke-server` + `smoke-stdio`) without mutating any host config files.

### 8.1 Empirical Compatibility Matrix

| Dimension | Claude Code `2.1.353` | Codex CLI `0.179.0` | Antigravity `agy 1.6.1` | Design Impact (Locked In) |
| --- | --- | --- | --- | --- |
| **Wire Protocol Observed** | Probes `POST server/discover` (`MCP-Protocol-Version: 2026-07-28`, `_meta["io.modelcontextprotocol/protocolVersion"]`), falls back cleanly to **`2025-11-25`** (`initialize` + `Mcp-Session-Id` + `GET` SSE) | Speaks **`2025-06-18`** directly on HTTP (`initialize` + `Mcp-Session-Id` + `GET` SSE + `DELETE`); probes `server/discover` -> `initialize` on `stdio` | Probes `POST server/discover` (`2026-07-28`), falls back cleanly to **`2025-11-25`** (`initialize` + `GET` SSE + `DELETE`) | Implement `2025-11-25` / `2025-06-18` `Mcp-Session-Id` + `GET` SSE + `DELETE` first (100% coverage today); layer full `2026-07-28` `server/discover` + `subscriptions/listen` next. |
| **`Authorization: Bearer` on Loopback TCP** | **PASS** — sent on every `POST` and `GET` SSE; `mcp-needs-auth-cache.json` absent (`0` OAuth storms) | **PASS** — `http_headers = { Authorization = "Bearer ..." }` sent on every `POST`, `GET` SSE, and `DELETE` | **PASS** — `headers: {"Authorization": "Bearer ..."}` sent on every `POST`, `GET` SSE, and `DELETE` | Enforce `Authorization: Bearer <local.token>` + loopback `Host` + reject browser `Origin` on loopback TCP; move `/api/v1/*` to `0600` UDS only. |
| **Mid-Session HTTP `GET` SSE `list_changed`** | *Unverified live multi-turn* (`claude auth status` reports `loggedIn: false`; `GET` SSE opens cleanly on `claude mcp list`) | **FAIL (CONFIRMED)** — `GET` SSE opens, server pushes `list_changed`, **`0` `tools/list` re-fetches**; Turn 2 still reports `NONE`; even `config/mcpServer/reload` does not refresh the loaded thread | **PASS (100% LIVE)** — single process: `phase=0` (`NONE`) -> push `list_changed` -> immediate `POST tools/list` -> Turn 2 invokes `smoke_ping` -> push `phase=0` -> immediate `tools/list` (`0`) -> Turn 3 reports `NONE` | **Proves Plane B (3-tool Gateway) is strictly mandatory for Codex mid-session ADD**; Plane A `GET` SSE delivers native live ADD/REMOVE on AGY (and Claude once re-authed & verified). |
| **Mid-Session `stdio` `list_changed` & CWD** | *Unverified live multi-turn* (needs `claude auth login`) | **FAIL on refresh (`0` `tools/list` re-fetch)**; **PASS on cleanup** (`orphan_alive=False`, grandchild PID `79680` reaped) | **PASS (100% LIVE)** — immediate `tools/list` on ADD & REMOVE; Turn 2 calls `stdio_echo` returning exact repo CWD; **PASS on cleanup** (`orphan_alive=False`, grandchild PID `78486` reaped) | `mcpscope stdio-shim` works live on AGY with exact CWD and zero orphans; Codex mid-session `stdio` ADD routes through isolated `daemon_managed` Plane B fallback. |
| **Instant Disable Block (`isError: true`)** | Covered by existing `canary-3vendor-notion.sh` (`HTTP 200 {"tools":[]}`, `0` 401 storms) | **PASS (100% LIVE)** — Turn 3 with `phase=0` immediately returns `{"isError":true,"content":[{"type":"text","text":"MCPScope: server disabled"}]}` even while Codex holds the stale tool schema | **PASS (100% LIVE)** — tool removed from context on Turn 3 AND blocked server-side | Daemon-side per-repo policy gate guarantees instant revocation across all 3 vendors. |
| **`404` Expired `Mcp-Session-Id` Recovery (Daemon Restart)** | *Unverified live multi-turn* (needs `claude auth login`) | **PASS (100% LIVE)** — Turn 2 received `404` -> auto-ran `initialize` + `notifications/initialized` + reopened `GET` SSE -> retried `tools/call` -> returned `SMOKE_PONG` in the same turn! | **PASS (100% LIVE)** — Turn 4 received `404` -> closed old SSE -> auto-ran `server/discover` + `initialize` + reopened `GET` SSE + `tools/list` -> succeeded `tools/call` in the same turn! | **A session goes on after a restart. `404` is only for a session that really ended:** a `DELETE`, an address that went away, or 24 hours without a request. The plain `404` was not enough later: after a restart in the middle of a turn, `agy 1.6.4` had no tools until the turn ended, and OpenCode never heard of a switch again, not even in new chats. The first `GET` SSE after a restart gets one `list_changed`. |
| **Attachment Mechanism (Physical vs Symlink & Special Cases)** | Physical `.mcp.json` **PASS**; nested `.worktrees/wt1/.mcp.json` **cleanly overrides** parent key (no duplicate); `~/.claude.json` `projects[<repo_realpath>].mcpServers` **cleanly coexists** with git-tracked `.mcp.json` in **both root & nested `.worktrees/wt1`** (`git status` clean) | Real `.codex/` dir preserving `.codex/skills/keep.md` + physical `.codex/config.toml` **PASS** (symlink also worked in `mcp list`, but physical file avoids Codex `#6646` overwrite hazards) | Physical `.agents/mcp_config.json` (`url` OR `serverUrl`) **PASS**; physical `.agents/plugins/mcpscope-repo` **PASS**; **out-of-repo symlink `.agents/plugins/mcpscope-repo` FAILED (`NONE`, `0` wire hits!)** | **Physical thin files are MANDATORY** (replaces all central symlinks, fixing a live AGY `1.6.1` failure!). Keep `.agents/plugins/mcpscope-repo` physical (no team `.agents/mcp_config.json` collision) and scan `.agents/mcp_config.json` in `audit.go`/`scanner.go`. Use `~/.claude.json` local-project opt-in fallback for git-tracked `.mcp.json`. |

### 8.2 Remaining Empirical Item (Non-Blocking for Phase 1)
- **Claude Code `2.1.353` live multi-turn `list_changed` & `404` recovery:** Could not run interactive LLM turns because `claude auth status` reported `loggedIn: false` on this host (`claude mcp list` wire/auth/nested/tracked probes all passed). Re-run the single-process multi-turn harness against `claude` after running `claude auth login` before finalizing Claude Plane A refresh telemetry copy.
- **Note on complementary process-restart/resume research:** Separate session research independently confirmed that fresh per-turn CLI invocations (`claude --resume --strict-mcp-config`, `codex exec resume -c mcp_servers.<name>.enabled=...`) achieve off->on->off via process restart + resume, whereas warm `codex app-server` threads do not reload MCP selections — matching our single-process Codex `0.179.0` findings above.

---

## 9. Phased Implementation Plan (Ready for Phase 1)

1. **Phase 1 — Single Canonical Home (`~/.mcpscope/`) & Hardened Physical Attachments:**
   - Consolidate defaults onto `~/.mcpscope/` (`MCPSCOPE_HOME`), delete `local_stub`/`default_mount`/`mcpscope mount`, ship journaled backed-up migration from `~/.config/mcpscope` + `~/.local/state/mcpscope` + `.local/mcpscope`.
   - Switch to physical thin files + SHA-256 receipts + root-anchored `.git/info/exclude`, structural `.codex/config.toml` patching inside a real `.codex/` dir, opt-in `~/.claude.json` fallback for git-tracked `.mcp.json`, remove `claude.passthrough.json` leak in `renderAgy`, add `~/.gemini/config/mcp_config.json` & `.agents/mcp_config.json` to `audit.go`/`scanner.go`, and fix `adopt.go` rollback error propagation.
2. **Phase 2 — Hardened Control Plane, Repo-Scoped Plane A, & Real `GET` SSE Push:**
   - Move `/api/v1/*` exclusively to `0600` UDS; enforce `Authorization: Bearer <local.token>` + loopback `Host` + reject browser `Origin` on TCP.
   - Replace `/mcp/s/<server>` with repo-scoped `/mcp/r/<repo-id>/s/<server>` backed by authoritative per-`(repo, server)` policy in RAM, epoch-fenced cache keys, monotonic upstream RPC IDs, incremental SSE decoding, real `sessionHub` (`GET` SSE `notifications/tools/list_changed` + `DELETE` + spec-compliant `404`), and detached macOS `LaunchAgent`.
3. **Phase 3 — Disjoint Plane B 3-Tool Gateway (`mcpscope`):**
   - Add `/mcp/r/<repo-id>/gateway` exposing `mcpscope_list`, `mcpscope_search_tools`, and `mcpscope_call_tool` with hard Plane A / Plane B disjointness (never trusting `readOnlyHint` as an auth boundary), instant mid-session server ADD across all 3 vendors (including Codex `0.179.0`), and optional next-session promotion to Plane A.
4. **Phase 4 — First-Run Global Onboarding & Vaulted Static Headers:**
   - Zero-TCC global inventory (`~/.claude.json`, `~/.codex/config.toml`, `~/.gemini/config/mcp_config.json`, Cursor, VS Code, Claude Desktop), deduplication, and opt-in vault import for inline-secret HTTP headers.
5. **Phase 5 — Unified Local `stdio` (`mcpscope stdio-shim` + Isolated `daemon_managed` Fallback):**
   - Ship `mcpscope stdio-shim` (exact client CWD/shell env/sandbox + live UDS toggle/kill + zero-orphan process-group reaping) as default, plus per-`(repo, worktree, config_gen)` isolated `daemon_managed` fallback for brand-new mid-session `stdio` additions via Plane B.

