package manifest

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
)

// LongSocketError says that nobody can listen on the control socket, because its path is too long for the system. That
// one says only "invalid argument".
type LongSocketError struct{ Reason, Fix string }

func (e *LongSocketError) Error() string { return e.Reason + ". " + e.Fix }

// CheckSocketPath returns a LongSocketError when the system takes no socket with this path.
func CheckSocketPath(path string) error {
	longest := len(syscall.RawSockaddrUnix{}.Path) - 1
	if len(path) <= longest {
		return nil
	}
	fix := "Choose a shorter path for it: "
	if path == SocketPath(filepath.Dir(filepath.Dir(path))) {
		fix = "Choose a folder with a shorter path in MCPSCOPE_STATE_DIR: "
	}
	return &LongSocketError{
		Reason: fmt.Sprintf("the path of the control socket is too long (%d characters, and the system allows %d)", len(path), longest),
		Fix:    fix + strings.Replace(ContractHome(path), "$HOME", "~", 1),
	}
}
