package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

func TestServiceEntry(t *testing.T) {
	onBoth(t, func(t *testing.T) {
		home := testHome(t)
		want := serviceEntry{`/opt/my "tools"/A&B/100%/$HOME\x/mcpscope`, `/state <1>`, `/cfg/$$x%%.json`}
		file := installEntry(t, want)
		if got, err := readEntry(file); err != nil || got != want {
			t.Errorf("read %+v, %v", got, err)
		}
		// A service without folders uses the standard ones, and so does a file that says nothing.
		standard := serviceEntry{stateDir: filepath.Join(home, ".mcpscope"), settings: filepath.Join(home, ".mcpscope", "manifest.json")}
		writeFile(t, file, "damaged")
		if got, err := readEntry(file); err != nil || got != standard {
			t.Errorf("read %+v, %v from a damaged file", got, err)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if _, err := readEntry(file); err == nil {
			t.Error("read a file that is not there")
		}
	})
}

// macOS runs an app that a person just downloaded from a folder that is gone after its end.
func TestNoServiceOfATranslocatedApp(t *testing.T) {
	testHome(t)
	s := serviceStatus{BinaryPath: "/private/var/folders/xy/T/AppTranslocation/01/d/MCPScope.app/Contents/Resources/bin/mcpscope", CanInstall: true}
	const want = "macOS runs this program from a temporary place, and a service would lose it there. Move MCPScope to Applications first."
	if err := s.mayChange("install"); err == nil || err.Error() != want {
		t.Error(err)
	}
	if err := s.mayChange("uninstall"); err != nil {
		t.Error(err)
	}
}

// `service restart` of a test once replaced the service of a real computer, because the test had its
// own folders, but there is only one installed service for each user.
func TestOnlyTheOwnServiceChanges(t *testing.T) { onBoth(t, testOnlyTheOwnServiceChanges) }

func testOnlyTheOwnServiceChanges(t *testing.T) {
	setUp := func(t *testing.T) (home string, manager *fakeServiceManager) {
		home = testHome(t)
		manager = &fakeServiceManager{t: t, home: home}
		manageWith(t, manager.call)
		return home, manager
	}
	thisProgramIsTemporary := func(t *testing.T) {
		t.Cleanup(func() { temporaryFolders = nil })
		temporaryFolders = []string{filepath.Dir(ownPath())}
	}

	t.Run("allowed", func(t *testing.T) {
		for name, change := range map[string]func(t *testing.T, home string, manager *fakeServiceManager){
			"no service": func(t *testing.T, _ string, _ *fakeServiceManager) { thisProgramIsTemporary(t) },
			"the same program": func(t *testing.T, _ string, _ *fakeServiceManager) {
				thisProgramIsTemporary(t)
				installEntry(t, ownEntry(ownPath()))
			},
			"an older program": func(t *testing.T, _ string, _ *fakeServiceManager) { installServiceFile(t) },
			"another name of the folder": func(t *testing.T, home string, _ *fakeServiceManager) {
				link := filepath.Join(home, "link")
				if err := os.Symlink(home, link); err != nil {
					t.Fatal(err)
				}
				if err := manifest.Save(filepath.Join(home, "manifest.json"), newManifest()); err != nil {
					t.Fatal(err)
				}
				installEntry(t, serviceEntry{"/opt/old/mcpscope", link, filepath.Join(link, "manifest.json")})
			},
			// migrate-home moved these folders, and the service still names the old ones.
			"a service of version 0.2": func(t *testing.T, home string, manager *fakeServiceManager) {
				t.Setenv("MCPSCOPE_HOME", "")
				manager.home = filepath.Join(home, ".mcpscope")
				installEntry(t, serviceEntry{"/opt/old/mcpscope", manifest.LegacyStateDir(), manifest.LegacyManifestPath()})
			},
		} {
			t.Run(name, func(t *testing.T) {
				home, manager := setUp(t)
				change(t, home, manager)
				succeeds(t, "service install", "Installed the service")
				if got, err := readEntry(servicePath(home)); err != nil || got != ownEntry(ownPath()) {
					t.Errorf("the service starts %+v, %v", got, err)
				}
			})
		}
	})

	t.Run("refused", func(t *testing.T) {
		for name, tc := range map[string]struct {
			change func(t *testing.T, home string) (file string)
			reason string
			wants  []string
		}{
			"another state folder": {func(t *testing.T, home string) string {
				return installEntry(t, serviceEntry{"/opt/old/mcpscope", "/real/state", "/real/manifest.json"})
			}, "other_setup", []string{"uses the folder /real/state, and this command uses ~, so nothing was changed.",
				"MCPSCOPE_STATE_DIR=/real/state MCPSCOPE_MANIFEST=/real/manifest.json mcpscope service "}},
			"another settings file": {func(t *testing.T, home string) string {
				return installEntry(t, serviceEntry{"/opt/old/mcpscope", home, "/real/manifest.json"})
			}, "other_setup", []string{"uses the settings file /real/manifest.json, and this command uses ~/manifest.json, so nothing was changed.",
				"MCPSCOPE_STATE_DIR=~ MCPSCOPE_MANIFEST=/real/manifest.json mcpscope service "}},
			"another home folder": {func(t *testing.T, home string) string {
				real := filepath.Join(home, "real")
				was := userHome
				t.Cleanup(func() { userHome = was })
				userHome = func() string { return real }
				t.Setenv("HOME", real)
				t.Setenv("MCPSCOPE_HOME", "")
				file := installServiceFile(t)
				t.Setenv("HOME", home)
				return file
			}, "other_setup", []string{"uses the folder ~/real/.mcpscope, and this command uses ~/.mcpscope"}},
			"a temporary program": {func(t *testing.T, _ string) string {
				thisProgramIsTemporary(t)
				return installEntry(t, ownEntry("/bin/sh"))
			}, "temporary_program", []string{filepath.Dir(ownPath()), "Use the program of that service: /bin/sh service "}},
			"a temporary program, and the other one is gone": {func(t *testing.T, _ string) string {
				thisProgramIsTemporary(t)
				return installServiceFile(t)
			}, "temporary_program", []string{"Move it to a lasting one first, such as ~/.local/bin"}},
		} {
			for _, verb := range []string{"install", "restart", "uninstall"} {
				t.Run(name+", "+verb, func(t *testing.T) {
					home, manager := setUp(t)
					file := tc.change(t, home)
					manager.start() // the real service
					before := readFile(t, file)
					manager.calls = nil
					out, err := captureRun(t, "service", verb, "--json")
					if err == nil || exitCode(err) != 1 {
						t.Fatalf("not refused: %v\n%s", err, out)
					}
					for _, want := range tc.wants {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("the refusal does not say %q:\n%v", want, err)
						}
					}
					if s := decode[serviceStatus](t, out); s.Reason != tc.reason {
						t.Errorf("reason %q in %s", s.Reason, out)
					}
					if readFile(t, file) != before || !manager.loaded || slices.ContainsFunc(manager.calls, func(c string) bool { return c != "print" && c != "is-active" }) {
						t.Errorf("the refused command did %v", manager.calls)
					}
				})
			}
		}
	})

	t.Run("refused, and nothing runs", func(t *testing.T) {
		home, _ := setUp(t)
		installEntry(t, serviceEntry{"/opt/old/mcpscope", "/real/state", "/real/manifest.json"})
		for verb, wantsOne := range map[string]bool{"install": true, "restart": true, "uninstall": false} {
			_, err := captureRun(t, "service", verb)
			if err == nil || strings.HasSuffix(err.Error(), "\nStart a service for the files of this command with: mcpscope serve") != wantsOne {
				t.Errorf("%s: %v", verb, err)
			}
		}
		succeeds(t, "service status", "Start it with: mcpscope serve", "The installed service uses the folder /real/state")
		breakKeyStore(t, home)
		succeeds(t, "service status", "MCPScope cannot open its key store, so a new service could not start. "+damagedStore, "The installed service uses the folder /real/state")
	})
}
