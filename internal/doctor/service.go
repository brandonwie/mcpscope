package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"runtime"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/version"
	"github.com/brandonwie/mcpscope/internal/words"
)

// restartService names the command only for an installed service. Every other one belongs to the program that started it.
func restartService() string {
	if status.ServiceInstalled() {
		return "Restart it with: mcpscope service restart"
	}
	if runtime.GOOS != "darwin" {
		return "Press Ctrl-C in the terminal running mcpscope serve or stop its start-up script, then start it again."
	}
	return "Quit the MCPScope app or stop the service in the terminal that runs it, then start it again."
}

// checkService asks the service how it is, and how each server is that goes through it. While the service runs, it can
// do without the key store, so the check of that one belongs to this.
func (r *Report) checkService(ctx context.Context, m *manifest.Manifest) {
	client, err := broker.NewClient(m.Broker)
	if err != nil {
		r.checkKeyStore(false)
		r.add(CheckResult{"broker.config", "fail", err.Error(), "The address of the service in the settings file is wrong.", "Correct the part \"broker\" of the settings file."})
		return
	}
	info, err := client.Info(ctx)
	r.BrokerReachable = err == nil
	opens := r.checkKeyStore(r.BrokerReachable)
	if err != nil {
		c := CheckResult{"broker.health", "warn", fmt.Sprintf("mcpscope daemon not reachable (%s): %v", client.Transport, err), "The service does not answer.", restartService()}
		var dial *net.OpError
		var long *manifest.LongSocketError
		switch {
		case errors.Is(err, fs.ErrPermission): // it can still run
			c.Message, c.Remediation = "The system blocks the connection to the service, as it does in a sandbox.", "Run `mcpscope doctor` in a normal terminal."
		case errors.As(err, &long):
			c.Message, c.Remediation = "The service cannot start, because "+long.Reason+".", long.Fix
		case errors.As(err, &dial) && dial.Op == "dial" && !dial.Timeout() && !opens:
			c.Message, c.Remediation = "The service cannot start without its key store.", "Repair the key store first."
		case errors.As(err, &dial) && dial.Op == "dial" && !dial.Timeout():
			c.Message, c.Remediation = "The service is not running.", startService()
			if last := status.WhyItEnded(context.WithoutCancel(ctx)); last != "" {
				c.Message = "The service cannot start. It ended with this error: " + last + "."
			}
		}
		r.add(c)
		return
	}
	health := CheckResult{"broker.health", "ok", "connected via " + client.Transport, "The service is running.", ""}
	if info.Version != "" && status.OtherBuild(info, version.Commit()) {
		health.Status, health.Remediation = "warn", restartService()
		health.Message = "The service runs a different build of MCPScope (" + failure.Clean(info.Version) + ")."
	}
	r.add(health)
	list, err := client.ListServers(ctx)
	if err != nil {
		r.add(CheckResult{"broker.servers", "warn", err.Error(), "The service did not list its servers.", restartService()})
		return
	}
	live := map[string]broker.ServerStatus{}
	for _, st := range list {
		live[st.Name] = st
	}
	refused := status.RefusedSignIns()
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		srv := m.Servers[name]
		st, known := live[srv.EffectiveBrokerID(name)]
		if srv.UsesDaemonProxy() || srv.UsesDaemonStdio() || srv.Transport == "stdio" && known {
			result := checkServer(name, srv, st, known, refused)
			if known && !st.Enabled && srv.EffectiveStdioMode() == "direct" {
				if status.ReachesService(m, name, srv) {
					result.Message = strings.TrimSpace(name + " is paused for Live sessions. " + status.DirectNotice(status.DirectRepos(m, name)))
				} else {
					result = CheckResult{result.Name, "ok", "stdio_mode=direct", "No repository uses " + name + " through the service.", ""}
				}
			}
			r.add(result)
		}
	}
}

func startService() string {
	if runtime.GOOS == "darwin" {
		return "Open the MCPScope app, or run: mcpscope service install"
	}
	return "Start it with: mcpscope service install. On a computer without systemd: mcpscope serve"
}

// checkServer says what stands between the agents and a server.
func checkServer(name string, srv manifest.ServerConfig, st broker.ServerStatus, known bool, refused func(string, string) bool) CheckResult {
	check := func(status, detail, message, remediation string) CheckResult {
		return CheckResult{"broker.server." + name, status, detail, message, remediation}
	}
	id, signIn := srv.EffectiveBrokerID(name), st.EffectiveOAuthStatus()
	remote := srv.Transport != "stdio"
	unsigned := slices.Contains([]string{"sign_in_required", "expired", "error"}, signIn) ||
		!st.Authenticated && strings.Contains(strings.ToLower(st.LastError), "auth") ||
		signIn == "authenticated" && (failure.SignInRefused(st.LastError) || refused(id, srv.URL))
	switch {
	case !known:
		return check("warn", "not registered in mcpscope daemon; run `mcpscope broker sync`",
			"The service does not know "+name+" yet.", "Tell it with: mcpscope broker sync")
	case !st.Enabled:
		return check("warn", "kill-switched (disabled in mcpscope daemon)",
			name+" is paused everywhere.", "Let agents use it again with: mcpscope resume "+name)
	case remote && signIn == "header_missing":
		return check("warn", "missing vaulted header secret; run mcpscope vault set-header",
			name+" needs a key.", "Save it with: "+saveKeys(name, missingKeys(srv)))
	case remote && signIn == "vaulted_header" && failure.KeyRefused(st.LastError):
		return check("warn", fmt.Sprintf("upstream rejected vaulted header (HTTP 401); rotate via `mcpscope vault set-header %s <HeaderName> --value-stdin`", name),
			"The key for "+name+" was rejected.", "Save a new one with: "+saveKeys(name, headersWith(srv, manifest.VaultedHeaderPrefix)))
	case remote && unsigned:
		return check("warn", fmt.Sprintf("needs login (oauth=%s); run `mcpscope broker login %s`", signIn, id),
			name+" needs a sign-in.", "Sign in with: mcpscope login "+name)
	case failure.Matters(st.LastError, st.Connected, st.ToolCount):
		text := failure.Clean(st.LastError)
		return check("warn", "last request failed: "+text,
			"The last request to "+name+" failed: "+text+".", "Test it with: mcpscope verify <repository> "+name)
	}
	detail := fmt.Sprintf("enabled=%v connected=%v tools=%d ", st.Enabled, st.Connected, st.ToolCount)
	if remote {
		detail += "oauth=" + signIn
	} else {
		detail += "stdio_mode=" + srv.EffectiveStdioMode()
	}
	return check("ok", detail, name+" is fine.", "")
}

// headersWith names the headers of a server whose values start with prefix.
func headersWith(srv manifest.ServerConfig, prefix string) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(srv.Headers)), func(header string) bool {
		return !strings.HasPrefix(srv.Headers[header], prefix)
	})
}

// missingKeys names the headers without a value. The service only says that there is one.
func missingKeys(srv manifest.ServerConfig) []string {
	headers := headersWith(srv, manifest.VaultedHeaderPrefix)
	if store, err := oauth.NewStore(manifest.DefaultStateDir()); err == nil {
		headers = slices.DeleteFunc(headers, func(header string) bool {
			_, saved := store.GetHeader(srv.Headers[header], srv.URL)
			return saved
		})
	}
	if len(headers) == 0 { // the service does not have the environment variable for one of these
		return headersWith(srv, "${")
	}
	return headers
}

// saveKeys returns the command for each header.
func saveKeys(name string, headers []string) string {
	commands := make([]string, len(headers))
	for i, header := range headers {
		commands[i] = fmt.Sprintf("mcpscope vault set-header %s %s --value-stdin", name, header)
	}
	return words.List(commands)
}
