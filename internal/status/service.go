package status

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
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
