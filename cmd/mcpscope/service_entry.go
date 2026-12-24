package main

import (
	"encoding/xml"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// serviceEntry is what launchd or systemd starts for an installed service.
type serviceEntry struct{ program, stateDir, settings string }

// userHome returns the home folder that launchd and systemd work with. HOME can name another one, in a
// test or for an agent with a profile of its own. It is a variable, because a test must not find the
// service of the computer it runs on.
var userHome = func() string {
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	home, _ := os.UserHomeDir()
	return home
}

// temporaryFolders lose their files sooner or later.
var temporaryFolders = []string{os.TempDir(), "/tmp", "/var/folders"}

// ownEntry returns the entry that this command writes.
func ownEntry(program string) serviceEntry {
	absolute := func(path string) string {
		if full, err := filepath.Abs(path); err == nil {
			return full
		}
		return path
	}
	return serviceEntry{program, absolute(manifest.DefaultStateDir()), absolute(manifest.DefaultManifestPath())}
}

// standardEntry returns the entry of a service that names no folders. The service manager does not have
// the variables of a shell.
func standardEntry() serviceEntry {
	home := filepath.Join(userHome(), ".mcpscope")
	return serviceEntry{stateDir: home, settings: filepath.Join(home, "manifest.json")}
}

// readEntry reads a LaunchAgent or a systemd unit.
func readEntry(path string) (serviceEntry, error) {
	entry := standardEntry()
	data, err := os.ReadFile(path)
	if err != nil {
		return entry, err
	}
	args := plistValue(data, "ProgramArguments").Strings
	if _, command, ok := strings.Cut(string(data), "\nExecStart="); ok {
		command, _, _ = strings.Cut(command, "\n")
		args = unitWords(command)
	}
	for i, arg := range args {
		switch {
		case i == 0:
			entry.program = arg
		case args[i-1] == "--state-dir":
			entry.stateDir = arg
		case args[i-1] == "--manifest":
			entry.settings = arg
		}
	}
	return entry, nil
}

// plistItem is an element in the main part of a property list.
type plistItem struct {
	Text    string   `xml:",chardata"`
	Strings []string `xml:"string"` // when it is a list
}

// plistValue returns what stands behind a key in the main part of a property list, or nothing.
func plistValue(data []byte, key string) plistItem {
	var list struct {
		Dict struct {
			Items []plistItem `xml:",any"`
		} `xml:"dict"`
	}
	_ = xml.Unmarshal(data, &list)
	for i, item := range list.Dict.Items {
		if item.Text == key && i+1 < len(list.Dict.Items) {
			return list.Dict.Items[i+1]
		}
	}
	return plistItem{}
}

var (
	unitWord    = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"|([^\s"]+)`)
	unquoteUnit = strings.NewReplacer(`\\`, `\`, `\"`, `"`, "%%", "%", "$$", "$").Replace
)

// unitWords splits a command line that renderUnit wrote.
func unitWords(command string) (words []string) {
	for _, m := range unitWord.FindAllStringSubmatch(command, -1) {
		words = append(words, unquoteUnit(m[1]+m[2]))
	}
	return words
}

// sameSetup reports whether e is a service for the files of own. A service of version 0.2 still names
// the folders that `mcpscope migrate-home` moved to the standard place.
func (e serviceEntry) sameSetup(own serviceEntry) bool {
	old := serviceEntry{stateDir: manifest.LegacyStateDir(), settings: manifest.LegacyManifestPath()}
	return e.sameFiles(own) || e.sameFiles(old) && own.sameFiles(standardEntry())
}

func (e serviceEntry) sameFiles(other serviceEntry) bool {
	return samePath(e.stateDir, other.stateDir) && samePath(e.settings, other.settings)
}

// samePath also knows a file or a folder by its other names, which links give it.
func samePath(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) || sameFolder(a, b) }

// temporary reports a program that will be gone, such as the one of a test.
func temporary(program string) bool {
	return slices.ContainsFunc(temporaryFolders, func(folder string) bool {
		folder, err := filepath.EvalSymlinks(folder)
		return err == nil && strings.HasPrefix(program, folder+string(filepath.Separator))
	})
}
