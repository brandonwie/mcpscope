package gitrepo

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// npm publish takes everything along that .git/info/exclude hides. The answers here are those of `npm pack`.
func TestPackageWith(t *testing.T) {
	const publishable = `{"name": "web-app", "version": "1.0.0"}`
	all := []string{".mcp.json", ".codex/config.toml", ".opencode/opencode.json"}
	for name, c := range map[string]struct {
		about string            // package.json
		files map[string]string // the ignore files
		want  []string
		rules string
	}{
		"no rules":                 {publishable, nil, all, ".gitignore"},
		"no package":               {"", nil, nil, ""},
		"a private package":        {`{"name": "web-app", "version": "1.0.0", "private": true}`, nil, nil, ""},
		"a public package":         {`{"name": "web-app", "version": "1.0.0", "private": false}`, nil, all, ".gitignore"},
		"no version":               {`{"name": "web-app"}`, nil, nil, ""},
		"no name":                  {`{"version": "1.0.0"}`, nil, nil, ""},
		"a mistake":                {`{"name": "web-app",`, nil, nil, ""},
		"other rules":              {publishable, map[string]string{".gitignore": "node_modules\n.env\n"}, all, ".gitignore"},
		"a rule for one file":      {publishable, map[string]string{".gitignore": ".mcp.json\n"}, all[1:], ".gitignore"},
		"rules for all":            {publishable, map[string]string{".gitignore": "/.*\n"}, nil, ""},
		"a rule takes one back":    {publishable, map[string]string{".gitignore": "/.*\n!.mcp.json\n"}, all[:1], ".gitignore"},
		"npm has rules of its own": {publishable, map[string]string{".gitignore": "/.*\n", ".npmignore": "test\n"}, all, ".npmignore"},
		"and they hide all":        {publishable, map[string]string{".npmignore": ".mcp.json\n.codex/\n.opencode\n"}, nil, ""},
		"a folder has rules":       {publishable, map[string]string{".codex/.gitignore": "*\n"}, []string{all[0], all[2]}, ".gitignore"},
		"rules of OpenCode":        {publishable, map[string]string{".opencode/.gitignore": "node_modules\npackage.json\n.gitignore\n"}, all, ".gitignore"},
		"a list":                   {`{"name": "web-app", "version": "1.0.0", "files": ["dist", "./lib/", "/index.js"]}`, nil, nil, ""},
		"an empty list":            {`{"name": "web-app", "version": "1.0.0", "files": []}`, nil, nil, ""},
		"a list with all":          {`{"name": "web-app", "version": "1.0.0", "files": ["*"]}`, map[string]string{".npmignore": ".mcp.json\n"}, all, "package.json"},
		"a list with JSON files":   {`{"name": "web-app", "version": "1.0.0", "files": ["*.json"]}`, nil, all[:1], "package.json"},
		"all JSON files":           {`{"name": "web-app", "version": "1.0.0", "files": ["**/*.json"]}`, nil, []string{all[0], all[2]}, "package.json"},
		"a list with an exception": {`{"name": "web-app", "version": "1.0.0", "files": ["*", "!.mcp.json", "!./.codex/"]}`, nil, all[2:], "package.json"},
		"a list and folder rules":  {`{"name": "web-app", "version": "1.0.0", "files": [".codex", ".mcp.json"]}`, map[string]string{".codex/.npmignore": "config.toml\n"}, all[:1], "package.json"},
	} {
		for _, below := range []string{"", "packages/a[1]"} { // the rules above a package do not count
			t.Run(name+" in "+below, func(t *testing.T) {
				top := t.TempDir()
				gitIn(t, top, "init", "-q")
				dir := filepath.Join(top, below)
				write := func(name, text string) {
					must(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
					must(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
				}
				for _, file := range all {
					write(file, "x")
				}
				for file, text := range c.files {
					write(file, text)
				}
				if c.about != "" {
					write("package.json", c.about)
				}
				must(t, os.MkdirAll(filepath.Join(top, ".git", "info"), 0o755))
				must(t, os.WriteFile(filepath.Join(top, ".git", "info", "exclude"), []byte("*\n"), 0o644))
				if below != "" {
					must(t, os.WriteFile(filepath.Join(top, ".gitignore"), []byte("*\n"), 0o644))
				}
				got := PackageWith(dir, all...)
				if got == nil {
					got = &Package{}
				} else if got.Name != "web-app" {
					t.Errorf("the name: %q", got.Name)
				}
				slices.Sort(got.Files)
				want := slices.Sorted(slices.Values(c.want))
				if !slices.Equal(got.Files, want) || got.Rules != c.rules {
					t.Errorf("%q by %q, not %q by %q", got.Files, got.Rules, want, c.rules)
				}
			})
		}
	}
}
