package scanner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/toml"
	"github.com/brandonwie/mcpscope/internal/words"
)

// OpenCodeConfigFiles lists the project files OpenCode 2 merges, weakest first.
// A later file replaces the whole entry of a server with the same name.
var OpenCodeConfigFiles = []string{
	"opencode.json",
	"opencode.jsonc",
	filepath.Join(".opencode", "opencode.json"),
	filepath.Join(".opencode", "opencode.jsonc"),
}

// ByteOrderMark can be the start of a text that a program on Windows saved. MCPScope reads over it and leaves it there.
const ByteOrderMark = "\ufeff"

func WithoutMark(raw []byte) []byte { return bytes.TrimPrefix(raw, []byte(ByteOrderMark)) }

// Entries returns the servers in a config file by name, each in the JSON form that most agents
// use. The scan, the review and the import all read a file this way, so that they agree about it.
// An error says in plain words what is wrong, and in which line.
func Entries(format string, raw []byte) (map[string]any, error) {
	if format == "codex" {
		doc, err := toml.Parse(string(raw))
		if err != nil {
			return nil, err
		}
		servers, err := group(doc, "mcp_servers")
		for _, entry := range servers {
			if obj, ok := entry.(map[string]any); ok && obj["http_headers"] != nil {
				obj["headers"] = obj["http_headers"]
			}
		}
		return servers, err
	}
	raw = WithoutMark(raw)
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil // an agent makes the file like this before it has a server
	}
	if format == "opencode" || format == "vscode" { // they allow comments
		raw = StripJSONC(raw)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New(words.JSONMistake(raw, err))
	} else if doc == nil { // the file says null
		return nil, errors.New("the file must start with {")
	}
	if format == "opencode" {
		return openCodeEntries(doc)
	}
	if doc["mcpServers"] == nil {
		return group(doc, "servers")
	}
	return group(doc, "mcpServers")
}

// group returns a named group of a file. It is nil when the file has none.
func group(doc map[string]any, name string) (map[string]any, error) {
	found, ok := doc[name].(map[string]any)
	if !ok && doc[name] != nil {
		return nil, fmt.Errorf("%s must be a group", name)
	}
	return found, nil
}

// openCodeEntries reads mcp.servers of OpenCode 2, and the form of version 1, which it still
// reads: there the names stand directly under mcp.
func openCodeEntries(doc map[string]any) (map[string]any, error) {
	mcp, err := group(doc, "mcp")
	if err != nil {
		return nil, err
	}
	servers, err := group(mcp, "servers")
	if err != nil {
		return nil, err
	}
	all := map[string]any{}
	for name, entry := range mcp {
		if OpenCodeServer(name) {
			all[name] = entry
		}
	}
	maps.Copy(all, servers)
	return all, nil
}

// OpenCodeServer reports whether a name directly under mcp is the one of a server, in the form of version 1.
func OpenCodeServer(name string) bool { return name != "servers" && name != "timeout" }

// StripJSONC turns JSON with comments and trailing commas into plain JSON. Strings stay
// untouched, so an address such as "https://x" survives, and every line keeps its number.
func StripJSONC(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	inString := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case inString:
			out = append(out, c)
			if c == '\\' && i+1 < len(raw) {
				i++
				out = append(out, raw[i])
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(raw) && raw[i+1] == '/':
			for i+1 < len(raw) && raw[i+1] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(raw) && raw[i+1] == '*':
			i += 2
			for i < len(raw) && !(raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/') {
				if raw[i] == '\n' {
					out = append(out, '\n')
				}
				i++
			}
			i++
		case c == '}' || c == ']':
			end := len(out)
			for end > 0 && strings.IndexByte(" \t\r\n", out[end-1]) >= 0 {
				end--
			}
			if end > 0 && out[end-1] == ',' {
				out = append(out[:end-1], out[end:]...)
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

// ParseCodexTOMLServers describes the servers in the settings of Codex.
func ParseCodexTOMLServers(content string) ([]DiscoveredServer, error) {
	entries, err := Entries("codex", []byte(content))
	return ExtractJSONServerMap(entries), err
}

// ExtractJSONServerMap describes servers in the form that Entries returns.
func ExtractJSONServerMap(entries map[string]any) []DiscoveredServer {
	out := []DiscoveredServer{}
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		if entry, ok := entries[name].(map[string]any); ok {
			out = append(out, describe(name, entry))
		}
	}
	return out
}

func describe(name string, entry map[string]any) DiscoveredServer {
	ds := DiscoveredServer{Name: name}
	disabled, _ := entry["disabled"].(bool)
	enabled, hasSwitch := entry["enabled"].(bool)
	ds.Disabled = disabled || hasSwitch && !enabled

	address, _ := entry["url"].(string)
	if address == "" {
		address, _ = entry["serverUrl"].(string)
	}
	if address != "" {
		ds.setAddress(address, entry)
	} else {
		ds.Transport, ds.SuggestedAuthTier = "stdio", "none"
		command, _ := entry["command"].(string)
		args := stringItems(entry["args"])
		// OpenCode keeps the command and its arguments in one list.
		if list := stringItems(entry["command"]); len(list) > 0 {
			command, args = list[0], append(list[1:], args...)
		}
		ds.setCommand(command, args)
		markStdioShim(&ds)
	}

	env, ok := entry["env"].(map[string]any)
	if !ok {
		env, _ = entry["environment"].(map[string]any) // OpenCode
	}
	for name, value := range env {
		ds.EnvKeys = append(ds.EnvKeys, name)
		text, _ := value.(string)
		ds.HasInlineSecrets = ds.HasInlineSecrets || manifest.HoldsSecret(name, text)
		ds.HasSecretRefs = ds.HasSecretRefs || manifest.HasSecretRefs(text)
	}
	headers, _ := entry["headers"].(map[string]any)
	for name, value := range headers {
		ds.HeaderKeys = append(ds.HeaderKeys, name)
		text, _ := value.(string)
		if ds.AlreadyBrokered && strings.EqualFold(name, "Authorization") && isBearerHeaderValue(text) {
			continue // the local token of MCPScope
		}
		ds.HasInlineSecrets = ds.HasInlineSecrets || manifest.HoldsSecret(name, text)
		ds.HasSecretRefs = ds.HasSecretRefs || manifest.HasSecretRefs(text)
	}
	if ds.Transport == "http" && !ds.AlreadyBrokered {
		if ds.OwnAccess = ownAccess(address, entry, headers); ds.OwnAccess != "" {
			ds.SuggestedAuthTier = "vendor_managed"
		}
		ds.HasSecretRefs = ds.HasSecretRefs || ds.OwnAccess == OwnReference
	}
	for key := range entry {
		if !slices.Contains(ownSettings, key) && !ds.AlreadyBrokered {
			ds.Options = append(ds.Options, key)
		}
	}
	slices.Sort(ds.EnvKeys)
	slices.Sort(ds.HeaderKeys)
	slices.Sort(ds.Options)
	return ds
}

// ownSettings are the settings of an entry that MCPScope knows: how to reach the server, the access, and
// the switch.
var ownSettings = []string{
	"type", "url", "serverUrl", "command", "args", "env", "environment", "enabled", "disabled",
	"headers", "http_headers", "env_http_headers", "bearer_token", "bearer_token_env_var", "oauth",
}

func stringItems(list any) []string {
	items, _ := list.([]any)
	var out []string
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// setCommand masks keys and passwords: people read the command before they trust it, and they
// share what they see.
func (ds *DiscoveredServer) setCommand(command string, args []string) {
	var found bool
	ds.Command, ds.Args, found = manifest.RedactCommand(command, args)
	ds.HasInlineSecrets = ds.HasInlineSecrets || found
	ds.HasSecretRefs = ds.HasSecretRefs || manifest.HasSecretRefs(command) || slices.ContainsFunc(args, manifest.HasSecretRefs)
}

func (ds *DiscoveredServer) setAddress(address string, entry map[string]any) {
	ds.Transport, ds.SuggestedAuthTier = "http", "broker"
	ds.URL, ds.HasInlineSecrets = manifest.RedactText(address)
	ds.HasInlineSecrets = ds.HasInlineSecrets || entry["bearer_token"] != nil // of Codex
	if isLoopbackProxyPath(address) {
		ds.AlreadyBrokered, ds.SuggestedAuthTier = true, "already_brokered"
	}
}

// Why MCPScope does not take over a remote server when it connects a folder.
const (
	OwnSignIn    = "sign-in"   // the agent has an account of its own there
	OwnReference = "reference" // the agent fills in the key or the address from somewhere else
	OwnHeaders   = "headers"   // the entry has headers, and connecting would lose them
)

// With these, Codex and Claude Code get the key from the environment or from a program.
var keySettings = []string{"bearer_token_env_var", "env_http_headers", "http_headers_helper", "headersHelper"}

func ownAccess(address string, entry, headers map[string]any) string {
	reference := manifest.IsReference(address) || slices.ContainsFunc(keySettings, func(name string) bool { return entry[name] != nil })
	for _, value := range headers {
		text, _ := value.(string)
		reference = reference || manifest.IsReference(text)
	}
	switch {
	case reference:
		return OwnReference
	case entry["oauth"] != nil:
		return OwnSignIn
	case len(headers) > 0 || entry["bearer_token"] != nil:
		return OwnHeaders
	case vendorSignsIn(address):
		return OwnSignIn
	}
	return ""
}

func isLoopbackProxyPath(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if h != "127.0.0.1" && h != "localhost" && h != "::1" {
		return false
	}
	if _, ok := manifest.ParseGatewayPath(u.Path); ok {
		return true
	}
	_, _, ok := manifest.ParseBrokerPath(u.Path)
	return ok
}

// vendorSignsIn names the servers that accept only the sign-in of the agent.
func vendorSignsIn(address string) bool {
	lower := strings.ToLower(address)
	return strings.Contains(lower, "mcp.slack.com") || strings.Contains(lower, "api.githubcopilot.com") || strings.Contains(lower, "googleapis.com")
}

func isBearerHeaderValue(v string) bool {
	parts := strings.Fields(strings.TrimSpace(v))
	return len(parts) == 2 && strings.EqualFold(parts[0], "bearer") && len(parts[1]) >= 12
}
