// Package version holds the one version that the CLI, the daemon and the app share.
package version

import (
	"runtime/debug"
	"sync"
)

// Version is the release version. scripts/build-app.sh copies it into the app bundle.
const Version = "0.4.0"

// Commit returns the short Git commit this binary was built from, with "-dirty"
// when the tree had changes. It is empty when Go recorded no VCS data.
var Commit = sync.OnceValue(func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return commitFrom(info.Settings)
})

func commitFrom(settings []debug.BuildSetting) string {
	var revision, dirty string
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if revision == "" {
		return ""
	}
	if len(revision) > 12 {
		revision = revision[:12]
	}
	return revision + dirty
}
