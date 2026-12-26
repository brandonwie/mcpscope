package migrate

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const (
	notionEntry   = `"notion": {"type": "http", "url": "https://mcp.notion.com/mcp"}`
	linearEntry   = `"linear": {"type": "http", "url": "https://mcp.linear.app/mcp"}`
	postgresEntry = `"postgres-local": {"command": "postgres-mcp"}`

	b3Plugin = ".agents/plugins/b3-repo-mcp" // the plugin folder of B3 in a repository
)

// sandbox is a home folder with its own MCPScope, away from the settings of the developer.
type sandbox struct {
	*testing.T
	home, state, path string // path is the manifest
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &sandbox{T: t, home: home, state: filepath.Join(home, ".mcpscope")}
	s.path = filepath.Join(s.state, "manifest.json")
	for name, value := range map[string]string{
		"HOME": home, "MCPSCOPE_HOME": s.state, "MCPSCOPE_STATE_DIR": s.state, "MCPSCOPE_MANIFEST": s.path,
		"CLAUDE_CONFIG_DIR": "", "CODEX_HOME": "",
	} {
		t.Setenv(name, value)
	}
	return s
}

func (s *sandbox) must(err error) {
	s.Helper()
	if err != nil {
		s.Fatal(err)
	}
}

func (s *sandbox) write(path, text string) {
	s.Helper()
	s.must(os.MkdirAll(filepath.Dir(path), 0o755))
	s.must(os.WriteFile(path, []byte(text), 0o644)) // others may read it: that has to come back too
}

// read returns the text of a file, or "" when there is none.
func (s *sandbox) read(path string) string {
	s.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		s.Fatal(err)
	}
	return string(raw)
}

func (s *sandbox) git(dir string, args ...string) {
	s.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		s.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// newRepo makes a repository with one commit below the home folder.
func (s *sandbox) newRepo(rel string) string {
	s.Helper()
	dir := filepath.Join(s.home, rel)
	s.must(os.MkdirAll(dir, 0o755))
	initGitRepo(s.T, dir)
	return dir
}

func (s *sandbox) worktree(repo, rel string) string {
	s.Helper()
	dir := filepath.Join(s.home, rel)
	s.git(repo, "worktree", "add", "-q", "-b", filepath.Base(rel), dir)
	return dir
}

// catalog returns settings with some remote servers and no repository.
func catalog(names ...string) *manifest.Manifest {
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{},
	}
	address := map[string]string{"notion": "https://mcp.notion.com/mcp", "linear": "https://mcp.linear.app/mcp", "sentry": "https://mcp.sentry.dev/mcp", "figma": "https://mcp.figma.com/mcp"}
	for _, name := range names {
		m.Servers[name] = manifest.ServerConfig{Transport: "http", URL: address[name], BrokerID: name, AuthTier: "broker"}
	}
	return m
}

func (s *sandbox) save(m *manifest.Manifest) {
	s.Helper()
	s.must(manifest.Save(s.path, m))
}

// update writes the config files of all repositories again, as the service does.
func (s *sandbox) update() {
	s.Helper()
	_, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state, EnsureExclude: true})
	s.must(err)
}

func (s *sandbox) settings() *manifest.Manifest {
	s.Helper()
	m, err := manifest.Load(s.path)
	s.must(err)
	return m
}

// options connect a folder in the sandbox.
func (s *sandbox) options(repo string, change ...func(*AdoptOptions)) AdoptOptions {
	o := AdoptOptions{ManifestPath: s.path, StateDir: s.state, RepoPath: repo}
	for _, f := range change {
		f(&o)
	}
	return o
}

func (s *sandbox) connect(repo string, change ...func(*AdoptOptions)) *AdoptReport {
	s.Helper()
	rep, err := Adopt(s.options(repo, change...))
	s.must(err)
	return rep
}

func with(servers ...string) func(*AdoptOptions) {
	return func(o *AdoptOptions) { o.Servers = servers }
}

func takeover(o *AdoptOptions) { o.TakeoverForeign = true }

func (s *sandbox) restore(id string) *RestoreReport {
	s.Helper()
	rep, err := Restore(s.state, id)
	s.must(err)
	return rep
}

// last returns the newest backup.
func (s *sandbox) last() BackupRecord {
	s.Helper()
	list, err := ListBackups(s.state)
	s.must(err)
	if len(list) == 0 {
		s.Fatal("there is no backup")
	}
	return list[0]
}

// forget removes backups. A test that makes many of them in a moment would get ahead of the clock.
func (s *sandbox) forget(ids ...string) {
	s.Helper()
	for _, id := range ids {
		if id != "" { // a restore that changed nothing has no backup
			s.must(os.RemoveAll(filepath.Join(backupsRoot(s.state), id)))
		}
	}
}

// tree returns all files below some folders with their mode and text, without Git's own files
// and the backups.
func (s *sandbox) tree(dirs ...string) map[string]string {
	s.Helper()
	files := map[string]string{}
	for _, dir := range dirs {
		s.must(filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case path == filepath.Join(s.state, "backups"):
				return fs.SkipDir
			case strings.HasSuffix(path, ".lock"):
				return nil
			case strings.Contains(path, "/.git/") && !strings.Contains(path, "/.git/info"):
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			text := ""
			if d.Type()&fs.ModeSymlink != 0 {
				text, err = os.Readlink(path)
			} else if !d.IsDir() {
				text = s.read(path)
			}
			files[path] = info.Mode().String() + " " + text
			return err
		}))
	}
	return files
}

// files returns the whole home folder without the records of the renderer. These can differ, as long
// as they fit the files.
func (s *sandbox) files() map[string]string {
	s.Helper()
	all := s.tree(s.home)
	maps.DeleteFunc(all, func(path, _ string) bool { return strings.Contains(path, "/receipts") })
	return all
}

// records lists the repositories of which the renderer still knows something.
func (s *sandbox) records() (names []string) {
	s.Helper()
	found, _ := os.ReadDir(manifest.ReceiptsDir(s.state)) // without the folder there are none
	for _, file := range found {
		names = append(names, file.Name())
	}
	return names
}

// work returns the files of a home folder without the ones that MCPScope keeps for itself. A folder
// that goes and comes again can get another mode.
func (s *sandbox) work() map[string]string {
	s.Helper()
	files := s.files()
	maps.DeleteFunc(files, func(path, _ string) bool {
		return strings.HasPrefix(path, filepath.Join(s.state, "run")) || strings.HasPrefix(path, filepath.Join(s.state, "state"))
	})
	for path, text := range files {
		if strings.HasPrefix(text, "d") {
			files[path] = "a folder"
		}
	}
	return files
}

// same fails when files differ, and names them.
func (s *sandbox) same(when string, got, want map[string]string) {
	s.Helper()
	paths := maps.Clone(got)
	maps.Copy(paths, want)
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if got[path] != want[path] {
			s.Errorf("%s: %s\n got  %q\n want %q", when, path, got[path], want[path])
		}
	}
}

// hidden fails when Git sees a file with the access token: the next commit could publish it.
func (s *sandbox) hidden(when string, dirs ...string) {
	s.Helper()
	token, err := manifest.ReadLocalToken(s.state, s.settings().Broker.LocalTokenFile)
	if errors.Is(err, os.ErrNotExist) {
		return // no file has it yet
	}
	s.must(err)
	for _, dir := range dirs {
		out, err := exec.Command("git", "-C", dir, "ls-files", "-z", "--others", "--exclude-standard").Output()
		s.must(err)
		for _, rel := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
			path := filepath.Join(dir, rel)
			if _, err := os.Readlink(path); err == nil {
				continue // Git keeps only the target of a link
			}
			if rel != "" && strings.Contains(s.read(path), token) {
				s.Errorf("%s: Git sees %s with the access token", when, path)
			}
		}
	}
}
