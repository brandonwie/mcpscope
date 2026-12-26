package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// repositories makes web-app with a linked worktree, a submodule and a branch of another computer, and returns the
// folder around it.
func repositories(t *testing.T) (at func(parts ...string) string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	at = func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	for _, name := range []string{"lib", "web-app"} {
		gitIn(t, root, "init", "-q", name)
		must(t, os.WriteFile(at(name, "README.md"), []byte(name), 0o644))
		gitIn(t, at(name), "add", ".")
		gitIn(t, at(name), "commit", "-q", "-m", "first")
	}
	gitIn(t, at("web-app"), "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", at("lib"), "vendor/lib #1")
	gitIn(t, at("web-app"), "commit", "-q", "-m", "lib")
	gitIn(t, at("web-app"), "worktree", "add", "-q", "-b", "fix", at("web-app-fix"))
	must(t, os.MkdirAll(at("web-app", ".git", "refs", "remotes", "origin"), 0o755))
	must(t, os.WriteFile(at("web-app", ".git", "refs", "remotes", "origin", "HEAD"), []byte("ref: refs/remotes/origin/main\n"), 0o644))
	return at
}

func leadTo(t *testing.T, folder, gitDir string) {
	t.Helper()
	must(t, os.MkdirAll(folder, 0o755))
	must(t, os.WriteFile(filepath.Join(folder, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o644))
}

// A folder that came with a download can have a .git with one line that leads into a repository of the person. Its
// linked worktrees got the files of MCPScope with the access token then.
func TestAFolderWithTheGitFolderOfAnotherOne(t *testing.T) {
	at := repositories(t)
	web, fix, lib := at("web-app"), at("web-app-fix"), at("web-app", "vendor", "lib #1")
	letters := filepath.Join(web, ".GIT")
	if _, err := os.Stat(letters); err != nil {
		letters = filepath.Join(web, ".git") // this disk tells them apart
	}
	link := func(target string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			must(t, errors.Join(os.Mkdir(dir, 0o755), os.Symlink(target, filepath.Join(dir, ".git"))))
		}
	}
	file := func(target string) func(*testing.T, string) {
		return func(t *testing.T, dir string) { leadTo(t, dir, target) }
	}
	made := func(common string) func(*testing.T, string) { // a Git folder that says that it is a worktree
		return func(t *testing.T, dir string) {
			leadTo(t, dir, "./made-up")
			must(t, os.Mkdir(filepath.Join(dir, "made-up"), 0o755))
			for name, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "commondir": common + "\n", "gitdir": filepath.Join(dir, ".git") + "\n"} {
				must(t, os.WriteFile(filepath.Join(dir, "made-up", name), []byte(text), 0o644))
			}
		}
	}
	for _, tc := range []struct {
		name  string
		make  func(t *testing.T, dir string)
		other string
	}{
		{"a file with one line", file(filepath.Join(web, ".git")), web},
		{"a relative one", file("../web-app/.git"), web},
		{"a link", link(filepath.Join(web, ".git")), web},
		{"a link to a link", func(t *testing.T, dir string) {
			must(t, os.Symlink(filepath.Join(web, ".git"), at("short")))
			link(at("short"))(t, dir)
		}, web},
		{"other letters", file(letters), web},
		{"a worktree of the other one", file(filepath.Join(web, ".git", "worktrees", "web-app-fix")), fix},
		{"the .git of that worktree", link(filepath.Join(fix, ".git")), fix},
		{"a copy of that worktree", func(t *testing.T, dir string) { must(t, os.CopyFS(dir, os.DirFS(fix))) }, fix},
		{"a submodule of the other one", file(filepath.Join(web, ".git", "modules", "vendor", "lib #1")), lib},
		{"a submodule that is not checked out", func(t *testing.T, dir string) {
			gitIn(t, at(), "init", "-q", "mobile-app")
			must(t, os.WriteFile(at("mobile-app", "README.md"), []byte("mobile-app"), 0o644))
			gitIn(t, at("mobile-app"), "add", ".")
			gitIn(t, at("mobile-app"), "commit", "-q", "-m", "first")
			gitIn(t, at("mobile-app"), "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", at("lib"), "vendor/lib")
			gitIn(t, at("mobile-app"), "commit", "-q", "-m", "lib")
			gitIn(t, at("mobile-app"), "checkout", "-q", "HEAD~1")
			must(t, os.RemoveAll(at("mobile-app", "vendor")))
			leadTo(t, dir, at("mobile-app", ".git", "modules", "vendor", "lib"))
		}, at("mobile-app")},
		{"a folder that Git also gives a HEAD", file(filepath.Join(web, ".git", "refs", "remotes", "origin")), web},
		{"a repository without files", func(t *testing.T, dir string) {
			gitIn(t, web, "clone", "-q", "--no-checkout", web, at("no-files"))
			gitIn(t, at("no-files"), "worktree", "add", "-q", "--detach", at("no-files-fix"))
			leadTo(t, dir, at("no-files", ".git"))
		}, at("no-files")},
		{"a repository for the settings in another folder", func(t *testing.T, dir string) {
			gitIn(t, web, "init", "-q", "--bare", at("dotfiles.git"))
			gitIn(t, at("dotfiles.git"), "config", "core.bare", "false")
			gitIn(t, at("dotfiles.git"), "config", "core.worktree", at("lib"))
			leadTo(t, dir, at("dotfiles.git"))
		}, at("lib")},
		{"a made-up worktree", made(filepath.Join(web, ".git")), web},
		{"a part of the other one", nil, web}, // see below
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := at("download " + tc.name)
			if tc.make == nil {
				dir = filepath.Join(web, "docs")
				tc.make = file("../.git")
			}
			tc.make(t, dir)
			t.Cleanup(func() { _ = os.Remove(filepath.Join(dir, ".git")) })
			var other *Borrowed
			if place, err := Locate(dir); !errors.As(err, &other) || other.Folder != tc.other || !errors.Is(err, ErrNotGit) {
				t.Errorf("Locate = %+v, %v, want the other folder %s", place, err, tc.other)
			}
			if common, _ := CommonDir(dir); common != "" {
				t.Errorf("CommonDir = %s", common)
			}
			if shared, err := Shared(dir, "README.md"); err == nil {
				t.Errorf("Shared = %q, from the other repository", shared)
			}
			must(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
			if place, err := Locate(filepath.Join(dir, "src")); !errors.As(err, &other) {
				t.Errorf("Locate in it = %+v, %v", place, err)
			}
		})
	}
}

// Git itself makes most of these, and people make the others with their hands.
func TestAGitFolderInAnotherPlace(t *testing.T) {
	at := repositories(t)
	web, fix := at("web-app"), at("web-app-fix")
	gitIn(t, web, "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", "--detach", at("relative"))
	gitIn(t, web, "worktree", "add", "-q", "--detach", at("before"))
	must(t, os.Rename(at("before"), at("moved")))
	lib := filepath.Join(web, "vendor", "lib #1")
	gitIn(t, lib, "worktree", "add", "-q", "--detach", at("lib-fix"))
	gitIn(t, fix, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")

	must(t, os.MkdirAll(at("store"), 0o755)) // Git on a Mac does not make it
	gitIn(t, at(), "init", "-q", "--separate-git-dir", at("store", "docs-site.git"), "docs-site")
	gitIn(t, at("docs-site"), "commit", "-q", "--allow-empty", "-m", "first")
	gitIn(t, at("docs-site"), "worktree", "add", "-q", "--detach", at("docs-site-fix"))

	outside := func(name, gitDir string) {
		gitIn(t, at(), "init", "-q", name)
		must(t, os.MkdirAll(filepath.Dir(gitDir), 0o755))
		must(t, os.Rename(at(name, ".git"), gitDir))
		must(t, os.Symlink(gitDir, at(name, ".git")))
	}
	outside("api-server", at("store", "api-server.git"))
	outside("mobile-app", at("store", "mobile-app", ".git"))
	must(t, os.WriteFile(at("mobile-app", "README.md"), nil, 0o644))
	gitIn(t, at("mobile-app"), "add", ".")
	gitIn(t, at("mobile-app"), "commit", "-q", "-m", "first")
	gitIn(t, at("mobile-app"), "worktree", "add", "-q", "--detach", at("mobile-app-fix"))

	gitIn(t, at(), "clone", "-q", "--bare", at("lib"), at("notes", ".bare"))
	leadTo(t, at("notes"), "./.bare")
	gitIn(t, at("notes"), "worktree", "add", "-q", "--detach", at("notes", "main"))
	leadTo(t, at("beside"), "../notes/.bare")

	for name, want := range map[string]Place{
		"a worktree":                            {fix, web, filepath.Join(web, ".git")},
		"a worktree with relative paths":        {at("relative"), web, filepath.Join(web, ".git")},
		"a worktree that somebody moved":        {at("moved"), web, filepath.Join(web, ".git")},
		"a submodule":                           {lib, lib, filepath.Join(web, ".git", "modules", "vendor", "lib #1")},
		"a submodule in a worktree":             {filepath.Join(fix, "vendor", "lib #1"), filepath.Join(fix, "vendor", "lib #1"), filepath.Join(web, ".git", "worktrees", "web-app-fix", "modules", "vendor", "lib #1")},
		"a worktree of a submodule":             {at("lib-fix"), at("lib-fix"), filepath.Join(web, ".git", "modules", "vendor", "lib #1")},
		"git init --separate-git-dir":           {at("docs-site"), at("docs-site"), at("store", "docs-site.git")},
		"a worktree of that":                    {at("docs-site-fix"), at("docs-site-fix"), at("store", "docs-site.git")},
		"a link to a Git folder":                {at("api-server"), at("api-server"), at("api-server", ".git")},
		"a link to a Git folder with that name": {at("mobile-app"), at("mobile-app"), at("mobile-app", ".git")},
		"a bare repository in the folder":       {at("notes"), at("notes"), at("notes", ".bare")},
		"a worktree of the bare one":            {at("notes", "main"), at("notes", "main"), at("notes", ".bare")},
		"a folder beside the bare one":          {at("beside"), at("beside"), at("notes", ".bare")},
	} {
		if got, err := Locate(want.Top); err != nil || got != want {
			t.Errorf("%s: Locate = %+v, %v\nwant %+v", name, got, err, want)
		}
	}
}

// Git lists a worktree as long as its own notes are there, also when somebody removed the folder by hand and put
// another repository in its place.
func TestAnotherRepositoryInThePlaceOfAWorktree(t *testing.T) {
	at := repositories(t)
	common := at("web-app", ".git")
	for _, name := range []string{"cloned", "worktree of another one", "borrowed", "empty", "gone"} {
		gitIn(t, at("web-app"), "worktree", "add", "-q", "--detach", at(name))
		must(t, os.RemoveAll(at(name)))
	}
	gitIn(t, at(), "clone", "-q", at("lib"), at("cloned"))
	gitIn(t, at("lib"), "worktree", "add", "-q", "--detach", at("worktree of another one"))
	leadTo(t, at("borrowed"), at("lib", ".git"))
	gitIn(t, at("web-app"), "worktree", "add", "-q", "--detach", at("lib", "sub"))
	must(t, os.RemoveAll(at("lib", "sub")))
	must(t, os.Mkdir(at("lib", "sub"), 0o755)) // now a subfolder of another repository
	must(t, os.Mkdir(at("empty"), 0o755))      // Git begins like this too
	var got []string
	for _, w := range Worktrees(common) {
		got = append(got, w.Folder)
	}
	if want := []string{at("empty"), at("gone"), at("web-app-fix")}; !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	for folder, want := range map[string]bool{at("web-app"): true, at("web-app-fix"): true, at("cloned"): false, at("borrowed"): false, at("empty"): false, at("gone"): false} {
		if got := Belongs(folder, common); got != want {
			t.Errorf("Belongs(%s) = %v", folder, got)
		}
	}
}
