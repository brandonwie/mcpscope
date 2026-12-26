package renderer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// When MCPScope is killed in the middle of a render, the config files are written, but nothing says that
// MCPScope wrote them. The next render has to go on, and to know its entries again.
func TestRenderAfterItsReceiptWasLost(t *testing.T) {
	r := newSharedRepo(t)
	r.ownFiles()
	repo := r.m.Repos["web-app"]
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}}
	r.m.Servers["figma"] = manifest.ServerConfig{Transport: "stdio", Command: "figma-mcp", StdioMode: "direct"}
	repo.Servers["playwright"] = manifest.ServerToggle{Enabled: true}
	repo.Servers["figma"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	before := map[string]string{}
	for _, rel := range r.configs {
		before[rel] = r.read(rel)
	}

	receipt := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(r.dir, ".opencode/opencode.json")); err != nil { // its turn did not come
		t.Fatal(err)
	}
	r.render(Options{})
	for _, rel := range r.configs[:3] {
		if got := r.read(rel); got != before[rel] {
			t.Errorf("%s changed:\n%s", rel, got)
		}
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Error(err)
	}

	delete(repo.Servers, "notion")
	delete(repo.Servers, "playwright")
	r.render(Options{})
	for _, rel := range r.configs {
		if got := r.read(rel); strings.Contains(got, "notion") || strings.Contains(got, "playwright") {
			t.Errorf("MCPScope does not know its entries in %s any more:\n%s", rel, got)
		}
	}
	if got := r.read(".mcp.json"); !strings.Contains(got, r.postgres) {
		t.Errorf("the server of the owner is gone:\n%s", got)
	}
}

// What somebody added to an entry of MCPScope has to stay, also when no record tells that MCPScope wrote the entry. In
// the file of Codex the next render wrote over it without a word.
func TestAnAdditionWithoutARecord(t *testing.T) {
	for what, edit := range map[string]*strings.Replacer{
		"a timeout": strings.NewReplacer(`"headers": {`, `"timeout": 60000, "headers": {`, `http_headers =`, "tool_timeout_sec = 60\nhttp_headers ="),
		"a header":  strings.NewReplacer(`"Authorization": `, `"X-Team": "web", "Authorization": `, `"Authorization" = `, `"X-Team" = "web", "Authorization" = `),
	} {
		t.Run(what, func(t *testing.T) {
			r := newSharedRepo(t)
			r.render(Options{})
			r.must(os.Remove(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")))
			written := map[string]string{}
			for _, rel := range r.configs {
				written[rel] = r.read(rel)
				r.write(rel, edit.Replace(written[rel]))
			}

			rep, err := Render(r.m, r.opts)
			r.must(err)
			for rel, text := range written {
				a := r.about(rep, rel)
				if a.Status != "refused_drift" || a.Detail != changedReason([]string{"mcpscope", "notion"}) || r.read(rel) != edit.Replace(text) {
					t.Errorf("%+v\n%s", a, r.read(rel))
				}
			}
			r.render(Options{Takeover: true})
			for rel, text := range written {
				if got := r.read(rel); got != text {
					t.Errorf("%s after a takeover:\n%s", rel, got)
				}
			}
		})
	}
}

// MCPScope could not go on with a damaged record of the files that it wrote, and only named the file.
func TestADamagedRecordHasARepair(t *testing.T) {
	for _, text := range []string{"", "null", "{\"/web-app/.mcp"} {
		r := newSharedRepo(t)
		before := r.files()
		r.direct()
		r.render(Options{})
		want := r.files()
		path := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
		r.must(os.WriteFile(path, []byte(text), 0o600))
		_, err := Render(r.m, Options{EnsureExclude: true})
		if !errors.Is(err, ErrRecord) || !strings.HasPrefix(err.Error(), "web-app: MCPScope cannot read its record of the files that it wrote for web-app. Set it aside with `mv ") {
			t.Fatalf("%q: %v", text, err)
		}
		_, command, _ := strings.Cut(err.Error(), "`")
		command, _, _ = strings.Cut(command, "`")
		if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", command, err, out)
		}
		r.render(Options{})
		r.same("after the repair", r.files(), want)
		r.clean()
		r.same("after the clean", r.files(), before)
	}
	if os.Geteuid() == 0 {
		return // root can read everything
	}
	r := newSharedRepo(t)
	r.render(Options{})
	path := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	r.must(os.Chmod(path, 0))
	if _, err := Render(r.m, Options{}); !errors.Is(err, ErrRecord) || !strings.HasSuffix(err.Error(), "Allow it with `chmod u+rw "+ShellPath(path)+"`, and try again") {
		t.Error(err)
	}
}
