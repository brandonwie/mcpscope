package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/term"
	"github.com/brandonwie/mcpscope/internal/version"
)

// versions is what `version --json` prints. A part that is not there has an empty version.
type versions struct {
	CLIVersion     string `json:"cli_version"`
	CLICommit      string `json:"cli_commit"`
	CLIPath        string `json:"cli_path"`
	DaemonRunning  bool   `json:"daemon_running"` // it answers
	DaemonVersion  string `json:"daemon_version"`
	DaemonCommit   string `json:"daemon_commit"`
	DaemonOutdated bool   `json:"daemon_outdated"` // it answers, and it is another build
	AppVersion     string `json:"app_version"`
	AppCommit      string `json:"app_commit,omitempty"`
	AppPath        string `json:"app_path"`
	AppOutdated    bool   `json:"app_outdated"`
	Command        string `json:"command"` // what makes the service the same build, or empty when no command does
}

// appFolders are the places of the desktop app. A test must not look at the real one.
var appFolders = []string{"/Applications", "$HOME/Applications"}

func setupVersion(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	asJSON := jsonFlag(fs)
	return func([]string) error {
		v := versions{CLIVersion: version.Version, CLICommit: version.Commit(), CLIPath: ownPath()}
		info, serviceErr := askService(*path)
		if serviceErr == nil {
			v.DaemonRunning, v.DaemonVersion, v.DaemonCommit = true, info.Version, info.Commit
			if v.DaemonOutdated = status.OtherBuild(info, version.Commit()); v.DaemonOutdated && installedHere() {
				v.Command = "mcpscope service restart"
			}
		}
		v.findApp()
		if *asJSON {
			return printJSON(v)
		}
		v.print(term.New(os.Stdout), serviceErr)
		return nil
	}
}

func ownPath() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// askService returns who answers on the control socket.
func askService(manifestPath string) (*broker.DaemonInfo, error) {
	bc, err := serviceClient(manifestPath)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	info, err := bc.Info(ctx)
	return info, serviceError(err)
}

func (v *versions) findApp() {
	for _, folder := range appFolders {
		folder, err := manifest.ExpandHome(folder)
		if err != nil {
			continue
		}
		app := filepath.Join(folder, "MCPScope.app")
		data, _ := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
		if ver := plistValue(data, "CFBundleShortVersionString").Text; ver != "" {
			v.AppVersion, v.AppPath = ver, app
			v.AppCommit = plistValue(data, "MCPScopeCommit").Text
			v.AppOutdated = ver != version.Version || v.CLICommit != "" && v.AppCommit != "" && v.AppCommit != v.CLICommit
			return
		}
	}
}

func (v *versions) print(p *term.Printer, serviceErr error) {
	compare := func(other bool) string {
		if other {
			return p.Yellow("another version than this command")
		}
		return ""
	}
	service := []string{"service", "-", ""}
	if serviceErr == nil {
		service = []string{"service", build(v.DaemonVersion, v.DaemonCommit), compare(v.DaemonOutdated)}
	}
	rows := [][]string{{"mcpscope", build(v.CLIVersion, v.CLICommit), tilde(v.CLIPath)}, service}
	if v.AppPath != "" {
		rows = append(rows, []string{"app", build(v.AppVersion, v.AppCommit), tilde(v.AppPath) + "  " + compare(v.AppOutdated)})
	}
	p.Table("", rows)
	switch {
	case serviceErr != nil:
		p.Printf("%s\n", sentence(serviceErr.Error()))
	case v.DaemonOutdated:
		p.Printf("The service still runs the other version%s\n", restartHint())
	}
}
