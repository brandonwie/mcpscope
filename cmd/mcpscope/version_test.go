package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/version"
)

func TestVersionComparesTheParts(t *testing.T) {
	home := testHome(t)
	running := broker.DaemonInfo{Version: version.Version, Commit: version.Commit(), Revision: 1}
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(running) })
	read := func() versions {
		t.Helper()
		out, err := captureRun(t, "version", "--json")
		if err != nil {
			t.Fatal(err)
		}
		return decode[versions](t, out)
	}
	if v := read(); v.CLIVersion != version.Version || v.CLIPath != ownPath() || !v.DaemonRunning || v.DaemonVersion != version.Version || v.DaemonOutdated || v.Command != "" || v.AppVersion != "" {
		t.Errorf("the same build: %+v", v)
	}

	plist := filepath.Join(home, "Applications", "MCPScope.app", "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<!-- A comment, and a list before the version. -->
	<key>CFBundleURLTypes</key><array><dict><key>CFBundleShortVersionString</key><string>9.9.9</string></dict></array>
	<key>CFBundleShortVersionString</key>
	<string>0.1.2</string>
	<key>CFBundleVersion</key><string>3</string>
</dict>
</plist>`), 0o644); err != nil {
		t.Fatal(err)
	}
	running.Version = "0.1.0"
	if v := read(); !v.DaemonOutdated || v.Command != "" {
		t.Errorf("no command restarts a service that the app runs: %+v", v)
	}
	if out, err := captureRun(t, "version"); err != nil || !strings.Contains(out, "Quit the MCPScope app") || strings.Contains(out, "service restart") {
		t.Errorf("an old service of the app: %v\n%s", err, out)
	}
	installServiceFile(t)
	v := read()
	if !v.DaemonOutdated || v.DaemonVersion != "0.1.0" || v.Command != "mcpscope service restart" {
		t.Errorf("an old service: %+v", v)
	}
	if v.AppVersion != "0.1.2" || !v.AppOutdated || v.AppPath != filepath.Join(home, "Applications", "MCPScope.app") {
		t.Errorf("an old app: %+v", v)
	}
	out, err := captureRun(t, "version")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{version.Version, "0.1.0", "0.1.2", "mcpscope service restart"} {
		if !strings.Contains(out, want) {
			t.Errorf("the text does not name %s:\n%s", want, out)
		}
	}
	// Scripts read this line.
	if out, err := captureRun(t, "--version"); err != nil || out != "mcpscope "+version.Version+"\n" {
		t.Errorf("--version printed %q, %v", out, err)
	}
}

func TestOtherBuild(t *testing.T) {
	const commit = "0123456789ab"
	for _, tc := range []struct {
		what    string
		service broker.DaemonInfo
		commit  string // of this command
		want    bool
	}{
		{"the same commit", broker.DaemonInfo{Version: version.Version, Commit: commit, Revision: 1}, commit, false},
		{"another commit", broker.DaemonInfo{Version: version.Version, Commit: "ba9876543210", Revision: 1}, commit, true},
		{"a service that knows no commit", broker.DaemonInfo{Version: version.Version, Revision: 1}, commit, true},
		{"a service from before the revisions", broker.DaemonInfo{Version: version.Version, Commit: commit}, commit, true},
		{"another version", broker.DaemonInfo{Version: "0.1.0", Commit: commit, Revision: 1}, commit, true},
		{"a command that knows no commit", broker.DaemonInfo{Version: version.Version, Commit: commit, Revision: 1}, "", false},
	} {
		if got := otherBuild(&tc.service, tc.commit); got != tc.want {
			t.Errorf("%s: another build %v, want %v", tc.what, got, tc.want)
		}
	}
}

func TestVersionWithoutAService(t *testing.T) {
	testHome(t)
	out, err := captureRun(t, "version", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if v := decode[versions](t, out); v.DaemonRunning || v.DaemonOutdated || v.CLIVersion != version.Version {
		t.Errorf("%+v", v)
	}
	if text, err := captureRun(t, "version"); err != nil || !strings.Contains(text, "not running") {
		t.Errorf("%q, %v", text, err)
	}
}
