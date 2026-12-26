package main

import (
	"context"
	"flag"
	"os"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/term"
)

// serviceTimeout is a variable for the test.
var serviceTimeout = 15 * time.Second

func setupBroker(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	noBrowser := noBrowserFlag(fs)
	sshHost := sshFlag(fs)
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		verb, server := args[0], ""
		if len(args) == 2 {
			server = args[1]
		}
		if needs := verb == "login" || verb == "logout"; needs != (server != "") {
			if needs {
				return usagef("%s needs the name of a server", verb)
			}
			return usagef("%s takes no server", verb)
		}
		if *sshHost != "" && verb != "login" {
			return usagef("--ssh works only with login")
		}
		switch verb {
		case "status":
			return brokerStatus(*path, *asJSON)
		case "sync":
			return brokerSync(*path, *asJSON)
		case "activity":
			return showActivity(*path, *asJSON)
		}
		if *sshHost != "" {
			return loginOverSSH(*sshHost, server, *noBrowser, *asJSON, 3*time.Second)
		}
		m, err := loadManifest(*path)
		if err != nil {
			return err
		}
		id, err := serviceID(m, server)
		if err != nil {
			return err
		}
		if verb == "login" {
			return login(*path, id, *noBrowser, *asJSON)
		}
		if id, err = accountID(*path, catalogName(m, id)); err != nil { // the service would delete a stored key
			return err
		}
		return logout(*path, id, *asJSON)
	}
}

func brokerStatus(path string, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		down := bc.Health(ctx)
		servers := []broker.ServerStatus{}
		var listErr error
		if down == nil {
			if list, err := bc.ListServers(ctx); err != nil {
				listErr = err
			} else {
				servers = list
			}
		}
		for i, s := range servers { // an address can hold a key
			servers[i].URL, servers[i].LastError = failure.Address(s.URL), failure.Clean(s.LastError)
		}
		if asJSON {
			out := map[string]any{
				"reachable": down == nil, "transport": bc.Transport, "endpoint": bc.BaseURL,
				"socket": bc.SocketPath, "servers": servers,
			}
			if down != nil {
				out["error"] = down.Error()
			}
			return printJSON(out)
		}
		p := term.New(os.Stdout)
		if down != nil {
			p.Printf("%s\n", sentence(serviceError(down).Error()))
			return nil
		}
		p.Printf("The service is running with %s.\n", count(len(servers), "server", "servers"))
		var rows [][]string
		for _, s := range servers {
			name, problem := catalogName(m, s.ID), ""
			if failure.Matters(s.LastError, s.Connected, s.ToolCount) {
				problem = failure.Server{Name: name}.Explain(s.LastError).Cause
			}
			rows = append(rows, []string{name, signInWords(s.EffectiveOAuthStatus()), count(s.ToolCount, "tool", "tools"), problem})
		}
		p.Table("  ", rows)
		return listErr
	})
}

var signInStates = map[string]string{
	"authenticated": "signed in", "sign_in_required": "needs a sign-in", "expired": "needs a sign-in",
	"error": "needs a sign-in", "disabled": "paused", "none": "needs no sign-in",
	"vaulted_header": "has a stored key", "header_missing": "needs its key",
}

func signInWords(status string) string {
	if words := signInStates[status]; words != "" {
		return words
	}
	return status
}

func brokerSync(path string, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		res, err := bc.SyncCatalog(ctx, m)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(res)
		}
		say("The service read the manifest again. New: %d. Known before: %d.\n", len(res.Created), len(res.Skipped))
		for _, e := range res.Errors {
			warn("  could not add %s\n", e)
		}
		return nil
	})
}
