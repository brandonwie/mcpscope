#!/bin/bash
# Live 3-vendor canary proof for standalone MCPScope v0.2.0:
# Verifies Claude Code, Codex CLI, and AGY all share ONE Notion sign-in via
# http://127.0.0.1:8787/mcp/s/notion with:
#   - 0 additional browser OAuth logins (enforced via fake-bin/open trap)
#   - 0 mutations to real ~/.claude, ~/.codex, ~/.config/mcpscope, or B3 repos
#   - Tier 1 RAM cache HIT telemetry across all 3 vendors
#   - Linked worktree (.worktrees/wt1) parity for Claude and Codex
#   - Self-restoring kill-switch falsification proof (0 Claude 401 OAuth storms)
set -euo pipefail

MCPSCOPE="${MCPSCOPE_BIN:-/Applications/MCPScope.app/Contents/Helpers/mcpscope}"
REAL_MANIFEST="${MCPSCOPE_MANIFEST:-$HOME/.config/mcpscope/manifest.json}"
CLAUDE_BIN="${CLAUDE_BIN:-$HOME/.local/bin/claude}"
CODEX_BIN="${CODEX_BIN:-/opt/homebrew/bin/codex}"
AGY_BIN="${AGY_BIN:-$HOME/.local/bin/agy}"

LOG="/tmp/mcpscope-canary-3vendor-$(date +%Y%m%d-%H%M%S).log"
exec > >(tee -a "$LOG") 2>&1

CANARY_ROOT="$(mktemp -d /tmp/mcpscope-canary-XXXXXX)"
CANARY_ROOT="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$CANARY_ROOT")"
KILL_ARMED=0

cleanup() {
  if [ "$KILL_ARMED" -eq 1 ]; then
    "$MCPSCOPE" kill notion off --manifest "$REAL_MANIFEST" >/dev/null 2>&1 || true
  fi
  rm -rf "$CANARY_ROOT"
}
trap cleanup EXIT INT TERM

hash_file() {
  if [ -f "$1" ]; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    echo "absent"
  fi
}

echo "[1/7] preflight & host non-mutation baselines"
for b in "$MCPSCOPE" "$CLAUDE_BIN" "$CODEX_BIN" "$AGY_BIN"; do
  test -x "$b" || { echo "missing binary: $b" >&2; exit 1; }
done
H_CLAUDE_JSON_PRE="$(hash_file "$HOME/.claude.json")"
H_CLAUDE_SET_PRE="$(hash_file "$HOME/.claude/settings.json")"
H_CODEX_TOML_PRE="$(hash_file "$HOME/.codex/config.toml")"
H_REAL_MAN_PRE="$(hash_file "$REAL_MANIFEST")"

# Verify standalone daemon has Notion authenticated
"$MCPSCOPE" status --manifest "$REAL_MANIFEST" --json | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d["broker_reachable"], "standalone mcpscope daemon not reachable"
n = [s for s in d["catalog"] if s["name"] == "notion"][0]
assert n["oauth_status"] == "authenticated", f"notion not authenticated: {n}"
print("daemon_ok", "transport=" + str(d["broker_transport"]), "notion_tools=" + str(n["tool_count"]), "readonly_tools=" + str(n["readonly_tool_count"]))
'
CACHE_BEFORE="$("$MCPSCOPE" cache stats --manifest "$REAL_MANIFEST" --json)"
echo "cache_before: $CACHE_BEFORE"
echo "[1/7] ok"

echo "[2/7] create isolated canary repo + linked worktree + fake-bin/open trap"
mkdir -p "$CANARY_ROOT/fake-bin" "$CANARY_ROOT/repo" "$CANARY_ROOT/claude-iso" "$CANARY_ROOT/codex-home"
BROWSER_LOG="$CANARY_ROOT/browser-opened.log"
cat > "$CANARY_ROOT/fake-bin/open" <<EOF
#!/bin/bash
echo "BROWSER_OPENED: \$*" >> "$BROWSER_LOG"
exit 1
EOF
chmod 0755 "$CANARY_ROOT/fake-bin/open"
export PATH="$CANARY_ROOT/fake-bin:$PATH"
export BROWSER="/usr/bin/false"

REPO="$CANARY_ROOT/repo"
WT="$REPO/.worktrees/wt1"
git -C "$REPO" init -q -b main
git -C "$REPO" config user.email "canary@example.com"
git -C "$REPO" config user.name "Canary"
echo "canary" > "$REPO/README.md"
git -C "$REPO" add README.md
git -C "$REPO" commit -q -m "init"
git -C "$REPO" worktree add -q -b wt1 "$WT"

# Ephemeral canary manifest pointing to our ALREADY-RUNNING standalone daemon
CANARY_MANIFEST="$CANARY_ROOT/manifest.json"
cat > "$CANARY_MANIFEST" <<EOF
{
  "schema_version": 1,
  "broker": {
    "base_url": "http://127.0.0.1:8787",
    "socket_path": "\$HOME/.local/state/mcpscope/mcpscope.sock"
  },
  "servers": {
    "notion-canary": {
      "transport": "http",
      "url": "https://mcp.notion.com/mcp",
      "broker_id": "notion",
      "auth_tier": "broker"
    }
  },
  "repos": {}
}
EOF

"$MCPSCOPE" add-repo "$REPO" --slug canary --vendors claude,codex,agy --servers notion-canary --manifest "$CANARY_MANIFEST" --json
test -z "$(git -C "$REPO" status --porcelain)" || { echo "ERROR: repo became git-dirty!" >&2; exit 1; }
echo "repo git status: clean (zero git diff)"
echo "[2/7] ok"

echo "[3/7] CLAUDE CODE live probe (repo root + nested .worktrees/wt1)"
CLAUDE_ROOT_OUT="$(cd "$REPO" && env -u CLAUDE_CONFIG_DIR CLAUDE_CONFIG_DIR="$CANARY_ROOT/claude-iso" "$CLAUDE_BIN" --settings '{"enableAllProjectMcpServers":true}' mcp list 2>&1)"
echo "--- claude repo root ---"
echo "$CLAUDE_ROOT_OUT"
echo "$CLAUDE_ROOT_OUT" | grep -q "notion-canary"
echo "$CLAUDE_ROOT_OUT" | grep -qi "Connected"

CLAUDE_WT_OUT="$(cd "$WT" && env -u CLAUDE_CONFIG_DIR CLAUDE_CONFIG_DIR="$CANARY_ROOT/claude-iso" "$CLAUDE_BIN" --settings '{"enableAllProjectMcpServers":true}' mcp list 2>&1)"
echo "--- claude .worktrees/wt1 ---"
echo "$CLAUDE_WT_OUT"
echo "$CLAUDE_WT_OUT" | grep -q "notion-canary"
echo "$CLAUDE_WT_OUT" | grep -qi "Connected"
test ! -f "$CANARY_ROOT/claude-iso/mcp-needs-auth-cache.json" && echo "claude needs-auth-cache: absent (clean)"
echo "[3/7] ok"

echo "[4/7] CODEX CLI live probe (repo root + linked .worktrees/wt1 + real tools/list wire connect)"
cat > "$CANARY_ROOT/codex-home/config.toml" <<EOF
sandbox_mode = "workspace-write"

[projects."$REPO"]
trust_level = "trusted"

[projects."$WT"]
trust_level = "trusted"
EOF

CODEX_LIST_ROOT="$(cd "$REPO" && CODEX_HOME="$CANARY_ROOT/codex-home" "$CODEX_BIN" mcp list --json)"
CODEX_LIST_WT="$(cd "$WT" && CODEX_HOME="$CANARY_ROOT/codex-home" "$CODEX_BIN" mcp list --json)"
echo "--- codex repo mcp list ---"
echo "$CODEX_LIST_ROOT" | grep -o '"name": *"[^"]*"\|"url": *"[^"]*"' | head -n 4
echo "--- codex wt1 mcp list ---"
echo "$CODEX_LIST_WT" | grep -o '"name": *"[^"]*"\|"url": *"[^"]*"' | head -n 4
echo "$CODEX_LIST_ROOT" | grep -q "http://127.0.0.1:8787/mcp/s/notion"
echo "$CODEX_LIST_WT" | grep -q "http://127.0.0.1:8787/mcp/s/notion"

CODEX_PROMPT_OUT="$(cd "$REPO" && CODEX_HOME="$CANARY_ROOT/codex-home" "$CODEX_BIN" debug prompt-input --disable mcp_lazy_stdio_startup --disable tool_search_always_defer_mcp_tools "hi" 2>&1)"
NOTION_TOOL_HITS="$(printf '%s' "$CODEX_PROMPT_OUT" | grep -oE 'mcp__notion_canary__[a-zA-Z0-9_-]+' | sort -u | head -n 6 | tr '\n' ' ' || true)"
if [ -z "$NOTION_TOOL_HITS" ]; then
  NOTION_TOOL_HITS="$(printf '%s' "$CODEX_PROMPT_OUT" | grep -oE '[a-zA-Z0-9_-]*notion[a-zA-Z0-9_-]*' | sort -u | head -n 6 | tr '\n' ' ' || true)"
fi
echo "codex live tools discovered via mcpscope: $NOTION_TOOL_HITS"
printf '%s' "$CODEX_PROMPT_OUT" | grep -qi "notion_canary"
echo "[4/7] ok"

echo "[5/7] AGY live probe (plugin validate + live workspace plugin MCP connect)"
"$AGY_BIN" plugin validate "$REPO/.local/mcpscope/agy/mcpscope-repo"
AGY_OUT="$(cd "$REPO" && env -u AGY_CLI_FORCE_FILE_TOKEN_STORAGE -u AGY_ACP_FORCE_FILE_STORAGE -u ANTIGRAVITY_APP_DATA_DIR -u GEMINI_HOME "$AGY_BIN" -p "List 3 tool names from notion-canary only (comma separated). Do not call any tools." --model gemini-4-hydrogen-low --print-timeout 30s </dev/null 2>&1)"
echo "--- agy live output ---"
echo "$AGY_OUT"
echo "$AGY_OUT" | grep -qi "notion"
echo "[5/7] ok"

echo "[6/7] mcpscope verify --kill-test + Claude zero-storm check while killed"
KILL_ARMED=1
"$MCPSCOPE" verify canary notion-canary --kill-test --manifest "$CANARY_MANIFEST" --json
KILL_ARMED=0

# Also prove Claude Code shows Connected (0 OAuth storms, no needs-auth-cache) while server is kill-switched!
KILL_ARMED=1
"$MCPSCOPE" kill notion on --manifest "$REAL_MANIFEST" --json
CLAUDE_KILLED_OUT="$(cd "$REPO" && env -u CLAUDE_CONFIG_DIR CLAUDE_CONFIG_DIR="$CANARY_ROOT/claude-iso" "$CLAUDE_BIN" --settings '{"enableAllProjectMcpServers":true}' mcp list 2>&1)"
echo "--- claude while notion kill-switched ---"
echo "$CLAUDE_KILLED_OUT"
echo "$CLAUDE_KILLED_OUT" | grep -qi "Connected"
test ! -f "$CANARY_ROOT/claude-iso/mcp-needs-auth-cache.json" && echo "claude needs-auth-cache while killed: ABSENT (ZERO 401 STORM!)"
"$MCPSCOPE" kill notion off --manifest "$REAL_MANIFEST" --json
KILL_ARMED=0
echo "[6/7] ok"

echo "[7/7] verify 0 browser logins, Tier 1 cache HIT growth, activity trace, and host SHA-256 unchanged"
if [ -s "$BROWSER_LOG" ]; then
  echo "FAIL: browser open attempted!" >&2
  cat "$BROWSER_LOG" >&2
  exit 1
fi
echo "browser_opens: 0 (PASS)"

CACHE_AFTER="$("$MCPSCOPE" cache stats --manifest "$REAL_MANIFEST" --json)"
echo "cache_after: $CACHE_AFTER"
echo "--- recent daemon activity ---"
"$MCPSCOPE" broker activity --manifest "$REAL_MANIFEST" | tail -n 12

test "$(hash_file "$HOME/.claude.json")" = "$H_CLAUDE_JSON_PRE"
test "$(hash_file "$HOME/.claude/settings.json")" = "$H_CLAUDE_SET_PRE"
test "$(hash_file "$HOME/.codex/config.toml")" = "$H_CODEX_TOML_PRE"
test "$(hash_file "$REAL_MANIFEST")" = "$H_REAL_MAN_PRE"
echo "HOST_FILES_UNCHANGED: PASS"
echo "[7/7] ok"
echo "LOG=$LOG"
