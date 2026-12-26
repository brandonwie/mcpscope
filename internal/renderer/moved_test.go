package renderer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// direct gives the repository two servers that each agent starts itself. No entry of them shows that it is
// from MCPScope. The owner has postgres-local already in two files, just as MCPScope writes it.
func (r *sharedRepo) direct(dirs ...string) {
	r.t.Helper()
	for name, args := range map[string][]string{"playwright": nil, "postgres-local": {"--port", "5432"}} {
		r.m.Servers[name] = manifest.ServerConfig{Transport: "stdio", Command: name, Args: args, StdioMode: "direct", AuthTier: "none"}
		r.m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	for _, dir := range dirs {
		r.write(dir+"/.mcp.json", `{"mcpServers": {"postgres-local": `+r.postgres+`}}`)
		r.write(dir+"/"+OpenCodeConfigRel, `{"mcp": {"servers": {"postgres-local": {"type": "local", "command": ["postgres-local", "--port", "5432"]}}}}`)
	}
}

// onlyDirect turns everything else off, so that no address in a file shows that it is from MCPScope.
func (r *sharedRepo) onlyDirect() {
	off, repo := false, r.m.Repos["web-app"]
	repo.Gateway = &off
	delete(repo.Servers, "notion")
	r.m.Repos["web-app"] = repo
}

// has fails when a config of a folder misses a server.
func (r *sharedRepo) has(dir, server string) {
	r.t.Helper()
	for _, rel := range r.configs {
		if text := r.read(dir + "/" + rel); !strings.Contains(text, server) {
			r.t.Errorf("%s is not in %s/%s:\n%s", server, dir, rel, text)
		}
	}
}

// Somebody moves a connected repository or a worktree. MCPScope knew its files only under their old names. So
// a plain command that it had written counted as the owner's: it stayed after a disconnect, or the next
// connect refused the file. And a server of the owner that looks like one of MCPScope counted as its own.
func TestAMovedFolder(t *testing.T) {
	for _, tc := range []struct {
		name string
		move func(r *sharedRepo, back bool) (slug, dir string) // the name and the folder after it
	}{
		{"the repository", func(r *sharedRepo, back bool) (string, string) {
			if back {
				r.moveTo("web-app")
			} else {
				r.moveTo("work/web-app")
			}
			return "web-app", "."
		}},
		{"the repository, connected under another name", func(r *sharedRepo, back bool) (string, string) {
			old := r.m.Repos["web-app"]
			if back {
				r.moveTo("web-app")
				return "", ""
			}
			r.moveTo("work/shop")
			r.m.Repos["shop"], r.m.Repos["web-app"] = r.m.Repos["web-app"], old
			return "shop", "."
		}},
		{"a worktree", func(r *sharedRepo, back bool) (string, string) {
			from, to := "../web-app-login", "../web-app-signup"
			if back {
				from, to = to, from
			}
			runGit(r.t, r.dir, "worktree", "move", from, to)
			return "web-app", to
		}},
	} {
		for _, between := range []bool{true, false} {
			t.Run(tc.name, func(t *testing.T) {
				r := newSharedRepo(t)
				runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", filepath.Join(r.home, "web-app-login"))
				r.direct(".", "../web-app-login")
				r.write(".git/info/exclude", "/.mcp.json\n") // the owner has this line too
				before := r.files()
				r.render(Options{})

				slug, dir := tc.move(r, false)
				if rep, err := Render(r.m, Options{RepoFilter: slug, CheckOnly: true}); err != nil || rep.Refused {
					t.Errorf("a check after the move: %+v %v", rep, err)
				}
				if between {
					if rep, err := Render(r.m, Options{RepoFilter: slug, EnsureExclude: true}); err != nil || rep.Refused {
						t.Fatalf("%+v %v", rep, err)
					}
					for _, server := range []string{"notion", "playwright", "postgres-local"} {
						r.has(dir, server)
					}
				}
				if rep, err := CleanRepo(r.m, slug); err != nil || len(leftOf(rep)) > 0 {
					t.Fatalf("%+v %v", rep, err)
				}
				tc.move(r, true)
				if slug != "web-app" { // the worktree still belongs to the old name
					delete(r.m.Repos, slug)
					r.clean()
				}
				r.same("after the clean", r.files(), before)
			})
		}
	}
}

// A folder can have many names: through a link, or with other letters on most Mac disks. MCPScope knew its files only
// under the name that somebody typed first. So a plain command that it had written counted as the owner's.
func TestAFolderUnderAnotherName(t *testing.T) {
	const slug = "web-app-login"
	for name, order := range map[string][2]string{
		"the repository": {"web-app", "web-app"},
		"a worktree that was connected on its own": {slug, "web-app"},
	} {
		for _, what := range []string{"through a link", "with other letters", "with all three of it"} {
			t.Run(name+" "+what, func(t *testing.T) {
				r := newSharedRepo(t)
				worktree := filepath.Join(r.home, slug)
				runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
				r.direct(".", "../"+slug)
				r.onlyDirect()
				folder := map[string]string{"web-app": r.dir, slug: worktree}[order[0]]
				other, there := r.otherNames(folder)[what]
				if !there {
					t.Skip("this disk tells the two names apart")
				}
				before, main := r.files(), r.m.Repos["web-app"]
				first := main
				first.Path = strings.Replace(other, r.home, "$HOME", 1)
				r.m.Repos[order[0]] = first
				r.render(Options{})

				if delete(r.m.Repos, order[0]); order[0] == slug {
					r.must(TakeReceipts(r.m, slug, "web-app", Options{}))
				}
				r.m.Repos["web-app"] = main
				r.render(Options{})
				r.clean()
				r.same("after the clean", r.files(), before)
			})
		}
	}
}

// Such a worktree also knows its files better than its main folder when it gets them back. The two receipts were under two
// names, so the older one counted, and a server of the owner that was like one from it went away.
func TestAServerOfTheOwnerUnderAnotherName(t *testing.T) {
	for _, what := range []string{"through a link", "with other letters", "with all three of it"} {
		t.Run(what, func(t *testing.T) {
			r := newSharedRepo(t)
			login := filepath.Join(r.home, "web-app-login")
			runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", login)
			other, there := r.otherNames(login)[what]
			if !there {
				t.Skip("this disk tells the two names apart")
			}
			r.direct()
			r.render(Options{})

			file, state := "../web-app-login/"+OpenCodeConfigRel, Options{StateDir: manifest.DefaultStateDir()}
			off, repo := false, r.m.Repos["web-app"]
			repo.Path, repo.Worktrees, repo.Gateway = other, "none", &off
			repo.Servers = map[string]manifest.ServerToggle{"notion": {Enabled: true}}
			r.m.Repos["login"] = repo
			r.must(TakeReceipts(r.m, "web-app", "login", state))
			r.render(Options{})
			r.write(file, strings.Replace(r.read(file), `"servers": {`, `"servers": {"playwright": {"type": "local", "command": ["playwright"]},`, 1))
			r.render(Options{})

			delete(r.m.Repos, "login")
			r.must(TakeReceipts(r.m, "login", "web-app", state))
			r.render(Options{})
			r.clean()
			if text := r.read(file); !strings.Contains(text, "playwright") || strings.Contains(text, "notion") {
				t.Errorf("only the server of the owner should be there: %s", text)
			}
		})
	}
}

// Many folders can move at once, and the files in them can be so much alike that only a few signs tell which
// folder was which. Here the owner has postgres-local in one of them only.
func TestFoldersThatMovedAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name      string
		agents    []string
		worktrees []string // the owner has postgres-local in the first one
		move      func(r *sharedRepo)
		back      func(r *sharedRepo)
	}{
		{"a repository with worktrees in it, to the name of one of them", []string{"claude", "opencode"}, []string{".worktrees/login", ".worktrees/signup"},
			func(r *sharedRepo) {
				r.moveTo("work/login")
				runGit(r.t, r.dir, "worktree", "repair", ".worktrees/login", ".worktrees/signup")
			},
			func(r *sharedRepo) {
				r.moveTo("web-app")
				runGit(r.t, r.dir, "worktree", "repair", ".worktrees/login", ".worktrees/signup")
			}},
		{"two worktrees that take each other's name", Agents, []string{"../a/login", "../a/signup"},
			func(r *sharedRepo) {
				r.must(os.Mkdir(filepath.Join(r.home, "b"), 0o755))
				runGit(r.t, r.dir, "worktree", "move", "../a/login", "../b/signup")
				runGit(r.t, r.dir, "worktree", "move", "../a/signup", "../b/login")
			},
			func(r *sharedRepo) {
				runGit(r.t, r.dir, "worktree", "move", "../b/signup", "../a/login")
				runGit(r.t, r.dir, "worktree", "move", "../b/login", "../a/signup")
			}},
		{"a worktree that is gone, and one that stays", []string{"claude", "opencode"}, []string{"../a/login", "../a/signup"},
			func(r *sharedRepo) { runGit(r.t, r.dir, "worktree", "remove", "--force", "../a/signup") },
			func(r *sharedRepo) { runGit(r.t, r.dir, "worktree", "add", "-q", "../a/signup", "wt1") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.write(".gitignore", "/.worktrees/\n")
			for i, dir := range tc.worktrees {
				runGit(t, r.dir, "worktree", "add", "-q", "-b", fmt.Sprintf("wt%d", i), dir)
			}
			off, repo := false, r.m.Repos["web-app"]
			repo.Gateway, repo.Vendors = &off, tc.agents
			r.m.Repos["web-app"] = repo
			r.direct(tc.worktrees[0])
			before := r.files()
			r.render(Options{})
			tc.move(r)
			r.render(Options{})
			r.clean()
			tc.back(r)
			r.same("after the clean", r.files(), before)
		})
	}
}

// Some tools copy files that Git ignores into a new worktree, and so do people. MCPScope refused a copy
// of its own file, and a plain command in it stayed after a disconnect.
func TestCopiedFiles(t *testing.T) {
	r := newSharedRepo(t)
	login := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", login)
	r.direct(".")
	before := r.files()
	repo := r.m.Repos["web-app"]
	repo.Worktrees = "none"
	r.m.Repos["web-app"] = repo
	r.render(Options{})
	repo.Worktrees = "auto"
	r.m.Repos["web-app"] = repo
	for _, rel := range append(r.configs, pluginDir+"/plugin.json") {
		r.write("../web-app-login/"+rel, r.read(rel))
	}
	r.render(Options{})
	for _, rel := range r.configs {
		if text := r.read("../web-app-login/" + rel); !strings.Contains(text, "playwright") || strings.Contains(text, r.dir+`"`) {
			t.Errorf("%s is not for this worktree:\n%s", rel, text)
		}
	}

	runGit(t, r.dir, "worktree", "add", "-q", "-b", "signup", "../web-app-signup")
	r.must(os.Rename(login, login+"-away")) // a copy of the files of a worktree that can come back
	for _, rel := range r.configs {
		r.write("../web-app-signup/"+rel, r.read("../web-app-login-away/"+rel))
	}
	r.render(Options{})
	r.clean()
	r.must(os.Rename(login+"-away", login))
	if files := r.shown(login); len(files) > 0 {
		t.Errorf("the worktree is back, and Git sees the access token in %v", files)
	}
	r.clean()
	runGit(t, r.dir, "worktree", "remove", "../web-app-signup")
	for _, rel := range []string{".mcp.json", OpenCodeConfigRel} { // nothing tells that the owner of the copy had it
		before[filepath.Join(login, rel)] = ""
	}
	r.same("after the clean", r.files(), before)
}

// Version 0.3 also wrote into a folder that had another name before, or the files of a whole family under the name of a
// worktree, and it did not look at what the other name had written there. Only the receipt that fitted better counted
// after the update. So the plain commands of the other name were the owner's, and stayed after a disconnect.
func TestTwoNamesForOneFile(t *testing.T) {
	receipts := func(slug string) string {
		return filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), slug+".json")
	}
	for _, more := range []string{"shop", "web-app"} { // has more servers in the file
		for name, join := range map[string]func(r *sharedRepo){
			"an old name": func(r *sharedRepo) {},
			"a worktree goes back after an update": func(r *sharedRepo) {
				raw, err := os.ReadFile(receipts("shop"))
				r.must(err)
				updated := strings.ReplaceAll(string(raw), `"unknown":`, `"joined":`) // this version wrote there again, and did not see the other receipt
				r.must(os.WriteFile(receipts("shop"), []byte(updated), 0o600))
				r.must(TakeReceipts(r.m, "shop", "web-app", Options{StateDir: manifest.DefaultStateDir()}))
				r.must(os.Remove(receipts("shop")))
			},
		} {
			t.Run(name+", more are from "+more, func(t *testing.T) {
				r := newSharedRepo(t)
				servers := map[string][]string{"shop": {"playwright"}, "web-app": {"postgres-local"}}
				servers[more] = append(servers[more], "sentry")
				off, repo := false, r.m.Repos["web-app"]
				repo.Vendors, repo.Gateway = []string{"opencode"}, &off // nothing in the file shows who wrote it
				saved := map[string]string{}
				for _, slug := range []string{"shop", "web-app"} {
					repo.Servers = map[string]manifest.ServerToggle{}
					for _, server := range servers[slug] {
						r.m.Servers[server] = manifest.ServerConfig{Transport: "stdio", Command: server, StdioMode: "direct", AuthTier: "none"}
						repo.Servers[server] = manifest.ServerToggle{Enabled: true}
					}
					r.m.Repos = map[string]manifest.RepoConfig{slug: repo}
					r.render(Options{})
					raw, err := os.ReadFile(receipts(slug))
					r.must(err)
					saved[slug] = strings.ReplaceAll(string(raw), `"joined":`, `"unknown":`) // version 0.3 did not note that
					r.must(os.Remove(receipts(slug)))                                        // so the next name does not look at it
				}
				for slug, text := range saved {
					r.must(os.WriteFile(receipts(slug), []byte(text), 0o600))
				}
				if text := r.read(OpenCodeConfigRel); !strings.Contains(text, "playwright") {
					t.Fatalf("the first name has no servers there: %s", text)
				}

				join(r)
				r.render(Options{})
				if text := r.read(OpenCodeConfigRel); strings.Contains(text, "playwright") || !strings.Contains(text, "postgres-local") {
					t.Errorf("the file does not have the servers of the repository: %s", text)
				}
				r.clean()
				if text := r.files()[filepath.Join(r.dir, OpenCodeConfigRel)]; strings.Contains(text, "command") {
					t.Errorf("after the clean: %s", text)
				}
			})
		}
	}
}

// A worktree with an entry of its own knows its files better than its main folder, which has only older receipts of them.
// There the owner can add a server that MCPScope took out, and it can be just as MCPScope had written it. With two of them
// more of the old receipt fits than of the new one.
func TestAServerOfTheOwnerThatIsLikeAnOldOne(t *testing.T) {
	r := newSharedRepo(t)
	login := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", login)
	r.direct()
	r.render(Options{})

	file, state := "../web-app-login/"+OpenCodeConfigRel, Options{StateDir: manifest.DefaultStateDir()}
	off, repo := false, r.m.Repos["web-app"]
	repo.Path, repo.Worktrees, repo.Gateway = login, "none", &off
	repo.Servers = map[string]manifest.ServerToggle{"notion": {Enabled: true}}
	r.m.Repos["login"] = repo
	r.must(TakeReceipts(r.m, "web-app", "login", state))
	r.render(Options{})
	if text := r.read(file); strings.Contains(text, "playwright") {
		t.Fatalf("the server is still there: %s", text)
	}
	r.write(file, strings.Replace(r.read(file), `"servers": {`, `"servers": {"playwright": {"type": "local", "command": ["playwright"]},
		"postgres-local": {"type": "local", "command": ["postgres-local", "--port", "5432"]},`, 1))
	r.render(Options{})

	delete(r.m.Repos, "login")
	r.must(TakeReceipts(r.m, "login", "web-app", state))
	r.render(Options{})
	r.clean()
	if text := r.read(file); !strings.Contains(text, "playwright") || !strings.Contains(text, "postgres-local") || strings.Contains(text, "notion") {
		t.Errorf("only the servers of the owner should be there: %s", text)
	}
}

// An entry that MCPScope wrote for another repository is its own too, so that one goes away. But a change that somebody
// made in it went away without a word, as if it had not been there.
func TestAChangedEntryForAnotherRepository(t *testing.T) {
	for name, move := range map[string]func(r *sharedRepo, edit func()) (slug string){
		"a worktree that belongs to the main folder again": func(r *sharedRepo, edit func()) string {
			main, repo := r.dir, r.m.Repos["web-app"]
			r.dir += "-login"
			runGit(r.t, main, "worktree", "add", "-q", "-b", "login", r.dir)
			repo.Path, repo.Worktrees = r.dir, "none"
			r.m.Repos["login"] = repo
			r.render(r.opts)
			edit()
			delete(r.m.Repos, "login")
			r.must(TakeReceipts(r.m, "login", "web-app", Options{}))
			return "web-app"
		},
		"a repository that moved": func(r *sharedRepo, edit func()) string {
			r.render(r.opts)
			edit()
			r.moveTo("work/shop")
			r.m.Repos["shop"] = r.m.Repos["web-app"]
			delete(r.m.Repos, "web-app")
			return "shop"
		},
		"a copy of a repository": func(r *sharedRepo, edit func()) string {
			r.render(r.opts)
			r.must(os.CopyFS(r.dir+"-2", os.DirFS(r.dir)))
			repo := r.m.Repos["web-app"]
			r.dir += "-2"
			repo.Path = r.dir
			r.m.Repos["web-app-2"] = repo
			edit()
			return "web-app-2"
		},
		"the files of the main folder over those of a worktree": func(r *sharedRepo, edit func()) string {
			main := r.dir
			r.dir += "-login"
			runGit(r.t, main, "worktree", "add", "-q", "-b", "login", r.dir)
			r.render(r.opts)
			for _, rel := range r.configs {
				r.write(rel, r.read(filepath.Join("..", filepath.Base(main), rel)))
			}
			edit()
			return "web-app"
		},
	} {
		for _, what := range []string{"nothing", "a timeout", "a variable for the token", "an argument"} {
			t.Run(name+" with "+what, func(t *testing.T) {
				r, change, edited := newSharedRepo(t), byHand[what], map[string]string{}
				r.commands()
				slug := move(r, func() {
					for _, rel := range r.configs {
						text := r.read(rel)
						if edited[rel] = change.edit(text); edited[rel] != text {
							r.write(rel, edited[rel])
						} else if what != "nothing" {
							t.Fatalf("no change in %s", rel)
						}
					}
				})
				rep, err := Render(r.m, Options{EnsureExclude: true, RepoFilter: slug})
				r.must(err)
				for rel, text := range edited {
					switch a := r.about(rep, rel); {
					case what == "nothing" && (a.refused() || !strings.Contains(r.read(rel), "/mcp/r/"+slug+"/gateway") || !strings.Contains(r.read(rel), `"`+r.dir+`"`)):
						t.Errorf("not taken over: %+v\n%s", a, r.read(rel))
					case what != "nothing" && (a.Status != "refused_drift" || a.Detail != changedReason(change.names) || r.read(rel) != text):
						t.Errorf("%+v\n%s", a, r.read(rel))
					}
				}
			})
		}
	}
}

// The owner can change a file before the move. A file with plain commands only shows nothing of MCPScope. And
// the receipts of version 0.3 do not name the servers in every file.
func TestSignsOfAMove(t *testing.T) {
	for _, tc := range []struct {
		name  string
		agent string
		do    func(r *sharedRepo)
	}{
		{"a changed file", "claude", func(r *sharedRepo) {
			r.write(".mcp.json", strings.Replace(r.read(".mcp.json"), `"mcpServers": {`, `"mcpServers": {"figma": {"command": "figma"},`, 1))
		}},
		{"only plain commands", "opencode", func(r *sharedRepo) {}},
		{"a receipt of version 0.3", "claude", func(r *sharedRepo) {
			r.receipts(func(files map[string]any) {
				rec := files[filepath.Join(r.dir, ".mcp.json")].(map[string]any)
				delete(rec, "server_hashes")
				delete(rec, "by_entry")
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.direct(".")
			off, repo := false, r.m.Repos["web-app"]
			if repo.Vendors = []string{tc.agent}; tc.agent == "opencode" {
				repo.Gateway = &off
				delete(repo.Servers, "notion")
			}
			r.m.Repos["web-app"] = repo
			r.render(Options{})
			tc.do(r)
			r.moveTo("work/web-app")
			r.clean()
			for _, rel := range []string{".mcp.json", OpenCodeConfigRel} {
				if text := r.read(rel); !strings.Contains(text, "postgres-local") || strings.Contains(text, "playwright") {
					t.Errorf("after the clean, %s has\n%s", rel, text)
				}
			}
		})
	}
}

// A plain command in the file of OpenCode shows nothing of MCPScope. The files beside it do.
func TestPlainCommandsWithoutTheReceipts(t *testing.T) {
	r := newSharedRepo(t)
	before := r.files()
	r.direct()
	r.onlyDirect()
	r.render(Options{})
	r.must(os.Remove(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")))
	r.clean()
	r.same("after the clean", r.files(), before)
}

// leftOf returns what a report says about files that are not clean.
func leftOf(rep *Report) (left []Action) {
	for _, a := range rep.Actions {
		if a.Status != "removed" && a.Status != "updated" && a.Status != "hidden" { // that is about a file of the owner
			left = append(left, a)
		}
	}
	return left
}

// A repository is gone, and another one has a server of its owner that MCPScope wrote just so into the first.
func TestAFolderThatIsNoMovedOne(t *testing.T) {
	r := newSharedRepo(t)
	r.direct()
	r.render(Options{})
	r.must(os.RemoveAll(r.dir))
	other := filepath.Join(r.home, "docs-site")
	r.must(os.Mkdir(other, 0o755))
	initGitRepo(t, other)
	repo := r.m.Repos["web-app"]
	repo.Path = "$HOME/docs-site"
	r.m.Repos["web-app"], r.dir = repo, other
	r.direct(".")
	before := r.files()
	r.render(Options{})
	r.clean()
	r.same("after the clean", r.files(), before)
}

// A command can be stopped after it cleaned everything. The next one knew nothing any more, and took a server
// of the owner for one of MCPScope.
func TestCleanAfterAClean(t *testing.T) {
	r := newSharedRepo(t)
	r.direct(".")
	before := r.files()
	r.render(Options{})
	r.clean()
	rep := r.clean()
	r.same("after the second clean", r.files(), before)
	for _, rel := range []string{".mcp.json", OpenCodeConfigRel} {
		if a := r.about(rep, rel); a.Status != "kept" || a.Detail != "kept the entry postgres-local, because nothing tells whether MCPScope wrote it" {
			t.Errorf("%+v", a)
		}
	}
}

// The main folder has the lines for all worktrees. When it moved between two connects, the second worktree did not know
// that they were MCPScope's, and they stayed after both had gone.
func TestLinesInAMainFolderThatMoved(t *testing.T) {
	for _, slugs := range [][]string{{"web-app-fix", "web-app-login"}, {"web-app-login", "web-app-fix"}} {
		r := newSharedRepo(t)
		r.write(".git/info/exclude", "*.log\n")
		repo := r.m.Repos["web-app"]
		delete(r.m.Repos, "web-app")
		dirs := map[string]string{}
		for _, slug := range slugs {
			dirs[slug] = filepath.Join(r.home, slug)
			runGit(t, r.dir, "worktree", "add", "-q", "-b", slug, dirs[slug])
		}
		connect := func(slug string) {
			repo.Path = dirs[slug]
			r.m.Repos[slug] = repo
			r.render(Options{RepoFilter: slug})
		}
		connect("web-app-fix")
		moved := filepath.Join(r.home, "code")
		r.must(os.Rename(r.dir, moved))
		runGit(t, moved, "worktree", "repair", dirs["web-app-fix"], dirs["web-app-login"])
		connect("web-app-login")
		for _, slug := range slugs {
			if rep, err := CleanRepo(r.m, slug); err != nil || rep.Refused {
				t.Fatalf("%+v %v", rep, err)
			}
			delete(r.m.Repos, slug)
		}
		if text := r.read("../code/.git/info/exclude"); text != "*.log\n" {
			t.Errorf("%v: %q", slugs, text)
		}
	}
}
