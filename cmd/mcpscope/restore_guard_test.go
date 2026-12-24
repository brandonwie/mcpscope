package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

func TestRestoreNamesWhatWouldBeLost(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	id := restoreID(t, succeeds(t, "adopt api-server"))
	succeeds(t, "adopt mobile-app")
	succeeds(t, "on notion --repo web-app")
	succeeds(t, "remove-repo docs-site")
	refuses(t, "restore "+id, "the repository mobile-app", "later changes of the repository web-app",
		"that you disconnected the repository docs-site", "mcpscope restore "+id+" --confirm overwrite")

	before := readFile(t, path)
	undo := restoreID(t, succeeds(t, "restore "+id+" --confirm overwrite", "Put api-server back"))
	if _, there := readManifest(t, path).Repos["mobile-app"]; there {
		t.Fatal("the restore kept later work, so it does not have to ask")
	}
	succeeds(t, "restore "+undo) // right after it, there is no later work
	if after := readFile(t, path); after != before {
		t.Errorf("the undo brought back\n%s\nwant\n%s", after, before)
	}
}

func TestRestoreNamesNewerKeysAndFiles(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	store, err := oauth.NewStore(home)
	if err != nil {
		t.Fatal(err)
	}
	signIn := func(access string) {
		t.Helper()
		if err := store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: "https://notion.example.com/mcp", AccessToken: access}); err != nil {
			t.Fatal(err)
		}
	}
	signIn("first")
	id := restoreID(t, succeeds(t, "init --empty --force"))
	signIn("second")
	later := time.Now().Add(time.Minute) // a backup knows its time only to the second
	if err := os.Chtimes(filepath.Join(manifest.VaultDir(home), "tokens.enc"), later, later); err != nil {
		t.Fatal(err)
	}
	refuses(t, "restore "+id, "the keys and sign-ins that are newer than the backup")

	succeeds(t, "restore "+id+" --confirm overwrite")
	id = restoreID(t, succeeds(t, "adopt web-app"))
	writeFile(t, "web-app/.mcp.json", `{"mcpServers":{}}`)
	refuses(t, "restore "+id, "your changes in ~/web-app/.mcp.json")
}
