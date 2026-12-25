package status

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/version"
)

// SystemdFolder exists while systemd runs the computer, see sd_booted(3). Tests change it, because
// they must not ask the systemd of the computer that they run on.
var SystemdFolder = "/run/systemd/system"

var goos = runtime.GOOS

// OtherBuild compares the service with this program, which was built from commit. A program that
// knows its commit is a release or a local build, and the same build of the service knows it too.
// Every service since 0.4 also counts its revisions, so one without them is older.
func OtherBuild(service *broker.DaemonInfo, commit string) bool {
	return service.Version != version.Version || commit != "" && (service.Commit != commit || service.Revision == 0)
}

// ServiceInstalled reports whether launchd or systemd runs the service. Only then can a command
// restart it.
func ServiceInstalled() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	file := filepath.Join(home, "Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist")
	if goos != "darwin" {
		config := cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
		file = filepath.Join(config, "systemd/user/dev.brandonwie.mcpscope.daemon.service")
	}
	fi, err := os.Stat(file)
	return err == nil && fi.Mode().IsRegular()
}

// CanInstallService reports whether `mcpscope service install` works on this computer. A Linux
// container often has no systemd, and a login over SSH can have none for its user.
func CanInstallService(ctx context.Context) bool {
	if goos == "darwin" {
		return true
	}
	if _, err := os.Stat(SystemdFolder); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Run() == nil
}

// ServiceLog returns the file for what the service prints.
func ServiceLog() string {
	return filepath.Join(manifest.LogsDir(manifest.DefaultStateDir()), "daemon.log")
}

// WhyItEnded returns the error with which the service ended. It is "" when the log is an old one: nobody
// starts the service, although this computer could.
func WhyItEnded(ctx context.Context) string {
	if !ServiceInstalled() && CanInstallService(ctx) {
		return ""
	}
	return LastWords()
}

// LastWords returns the error at the end of the log of the service, but not the one about a key store that somebody
// repaired since: its command would move the good one away.
func LastWords() string {
	last := failure.LastWords(ServiceLog())
	if oauth.Repaired(last) {
		return ""
	}
	return last
}
