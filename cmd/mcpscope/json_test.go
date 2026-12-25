package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// nulls returns the names of all fields that are null.
func nulls(name string, value any) (found []string) {
	switch v := value.(type) {
	case nil:
		return []string{name}
	case []any:
		for _, item := range v {
			found = append(found, nulls(name+"[]", item)...)
		}
	case map[string]any:
		for key, field := range v {
			found = append(found, nulls(key, field)...)
		}
	}
	return found
}

// Programs read the JSON of the commands. A list in it can be empty but is never null, because
// not every language can go through the items of null.
func TestNoListIsNull(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("KEY", "private-value")
	t.Chdir(home)
	writeFile(t, "b3.json", `{"servers":{"linear":{"transport":"http","url":"https://linear.example.com/mcp"}}}`)
	writeFile(t, ".claude.json", `{"mcpServers":{"figma":{"type":"http","url":"https://figma.example.com/mcp"}}}`)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	objects := []string{"render", "clean", "cache"} // these are no lists, and null says that there is none
	backup := ""
	for _, line := range strings.Split(strings.TrimSpace(`
backups
onboard
onboard --dry-run
onboard --apply
scan web-app
audit
audit api-server
status
doctor
version
service status
activity
adopt api-server --dry-run
adopt api-server --servers notion
restore BACKUP
adopt mobile-app --shadow
add-repo api-server
render
render --check
on notion --repo web-app
off notion --remove --repo web-app
off notion --remove --repo web-app
agents --repo web-app
agents claude agy --repo web-app
agents claude codex --repo web-app
trust web-app
remove notion --dry-run
remove notion
add notion https://notion.example.com/mcp
disallow playwright
verify web-app linear
verify web-app playwright
backups
pause linear
resume linear
login linear --no-browser
logout linear
vault set-header sentry X-Api-Key --from-env KEY
vault clear-headers sentry
broker status
broker sync
broker activity
cache stats
cache clear --server linear
cache mode on
remove-repo mobile-app
remove-repo api-server --clean
migrate-home --dry-run
import-b3 b3.json --force
status
audit
doctor
`), "\n") {
		out, err := captureRun(t, strings.Fields(strings.Replace(line, "BACKUP", backup, 1)+" --json")...)
		var doc any
		if e := json.Unmarshal([]byte(out), &doc); e != nil {
			t.Errorf("%s: %v (%v)\n%s", line, e, err, out)
			continue
		}
		if fields, ok := doc.(map[string]any); ok && fields["backup_id"] != nil {
			backup, _ = fields["backup_id"].(string)
		}
		if found := slices.DeleteFunc(nulls("the whole document", doc), func(name string) bool { return slices.Contains(objects, name) }); len(found) > 0 {
			t.Errorf("%s: null for %v\n%s", line, found, out)
		}
	}
}
