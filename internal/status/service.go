package status

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// SystemdFolder exists while systemd runs the computer, see sd_booted(3). Tests change it, because
// they must not ask the systemd of the computer that they run on.
var SystemdFolder = "/run/systemd/system"

var goos = runtime.GOOS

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
