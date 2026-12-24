package status

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// damage says in one line why MCPScope cannot use its settings. err is from loading the file.
func damage(path string, err error) string {
	if manifest.LegacyHomePending(path) {
		path = manifest.LegacyManifestPath()
	}
	if errors.Is(err, fs.ErrPermission) {
		return "MCPScope is not allowed to read its settings file " + ShortPath(path)
	}
	if errors.Is(err, manifest.ErrNewer) {
		return "MCPScope's settings file " + ShortPath(path) + " is from a newer MCPScope"
	}
	raw, _ := os.ReadFile(path)
	if where := plainKey(raw); where != "" {
		return "MCPScope's settings file " + ShortPath(path) + " holds a key or a password in plain text" + where
	}
	if inner := errors.Unwrap(err); inner != nil {
		err = inner // without the path
	}
	reason, at := err.Error(), int64(0)
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	if errors.As(err, &syntax) {
		at = syntax.Offset
	} else if errors.As(err, &kind) {
		reason, at = fmt.Sprintf("%s has a value of the wrong kind (%s)", cmp.Or(kind.Field, "the file"), kind.Value), kind.Offset
	}
	where := ""
	if 0 < at && at <= int64(len(raw)) {
		where = fmt.Sprintf(" in line %d", 1+bytes.Count(raw[:at-1], []byte("\n")))
	}
	return fmt.Sprintf("MCPScope's settings file %s is damaged%s: %s", ShortPath(path), where, failure.Clean(reason))
}

// plainKey says where the settings file holds a key itself, which MCPScope never accepts, and where the
// key belongs. It returns nothing when there is none.
func plainKey(raw []byte) string {
	var file struct{ Servers map[string]json.RawMessage }
	_ = json.Unmarshal(raw, &file) // a file with another mistake may name no server
	for _, name := range slices.Sorted(maps.Keys(file.Servers)) {
		var srv manifest.ServerConfig
		_ = json.Unmarshal(file.Servers[name], &srv)
		where, header := " (server "+failure.Printable(name)+")", nameOfKey(srv.Headers)
		switch {
		case header != "":
			return where + ". Take the header out of the file (and auth_tier, if it is there), and then save the key with: mcpscope vault set-header " +
				failure.Printable(name+" "+header) + " --value-stdin"
		case nameOfKey(srv.Env) == "" && manifest.CheckNoSecrets(string(file.Servers[name])) == nil:
			continue
		case srv.Transport == "stdio":
			return where + ". Write ${NAME} in its place, and set that variable where your agents start"
		}
		return where
	}
	for i, line := range bytes.Split(raw, []byte("\n")) {
		if manifest.CheckNoSecrets(string(line)) != nil {
			return fmt.Sprintf(" in line %d", i+1)
		}
	}
	return ""
}

// nameOfKey returns the first name whose value is a key and no reference to one.
func nameOfKey(values map[string]string) string {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if manifest.CheckNoSecretsKeyValue(name, values[name]) != nil {
			return name
		}
	}
	return ""
}
