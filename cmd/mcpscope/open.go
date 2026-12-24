package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

const appBundleID = "dev.brandonwie.mcpscope"

// appSections are the places in the desktop app that a link can show.
var appSections = []string{"overview", "repos", "servers", "activity", "connect", "health", "backups", "settings"}

// errNoApp is the answer on every other system than macOS.
var errNoApp = errors.New("the desktop app is only for macOS. Here, see the state of everything with: mcpscope status")

// openTool is a variable, because a test must not start the app of the computer it runs on.
var openTool = "/usr/bin/open"

func openApp(args ...string) error {
	if goos != "darwin" {
		return errNoApp
	}
	// The tool hands its variables on to an app that it starts. An agent would start the app on its own
	// settings that way, such as CLAUDE_CONFIG_DIR, so the tool gets none.
	if err := runTool(10*time.Second, []string{}, openTool, append([]string{"-b", appBundleID}, args...)...); err != nil {
		return fmt.Errorf("macOS could not open MCPScope.app. Is it in the Applications folder? Without the app, use: mcpscope status\n%w", err)
	}
	return nil
}

func setupOpen(*flag.FlagSet) action {
	return func(args []string) error {
		if len(args) == 0 { // the app then shows the section that was open last
			return openApp()
		}
		link := "mcpscope://show/" + args[0]
		if len(args) == 2 {
			name, err := appName(args[0], args[1])
			if err != nil {
				return err
			}
			link += "/" + url.PathEscape(name)
		}
		return openApp(link)
	}
}

// appName checks a name before the app gets it, because the app cannot tell the terminal
// that it knows no such server or repository.
func appName(section, name string) (string, error) {
	switch section {
	case "servers", "activity": // the activity of one server
		_, err := loadServer(manifest.DefaultManifestPath(), name)
		return name, err
	case "repos":
		m, err := loadManifest(manifest.DefaultManifestPath())
		if err != nil {
			return "", err
		}
		return findRepo(m, name)
	case "backups":
		return name, nil
	}
	return "", usagef("%s takes no name", section)
}
