package daemon

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The vault keeps a sign-in that the server refused. A pause and a restart both forget the last
// error, and status must still not call the account signed in.
func TestRefusedSignInIsRemembered(t *testing.T) {
	ctx := context.Background()
	url, now, _ := scriptedServer(t, answers{"tools/list": httpAnswer(http.StatusUnauthorized)})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url), "linear": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	signInto(t, d, client, "linear", url)
	kept := func() map[string]int64 {
		t.Helper()
		var stamps map[string]int64
		raw, err := os.ReadFile(refusedPath(d.opts.StateDir))
		noErr(t, err)
		noErr(t, json.Unmarshal(raw, &stamps))
		return stamps
	}
	asAgent(t, d, "notion", "tools/list", "{}")
	asAgent(t, d, "linear", "tools/list", "{}")
	want := map[string]int64{"notion": d.credentialStamp("notion", remoteServer(url)), "linear": d.credentialStamp("linear", remoteServer(url))}
	if got := kept(); want["notion"] == 0 || !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	noErr(t, client.DisableServer(ctx, "notion"))
	noErr(t, client.DisableServer(ctx, "linear"))
	d, client = restart(t, d, time.Hour, time.Hour)
	if got := kept(); !maps.Equal(got, want) {
		t.Fatalf("after a pause and a restart: got %v, want %v", got, want)
	}
	now.Store(&answers{"": rpcAnswer(`"result":{"tools":[]}`)})
	noErr(t, client.EnableServer(ctx, "notion"))
	log := readEvents(t, d)
	log.next("hello")
	asAgent(t, d, "notion", "tools/list", "{}")
	if got := log.catchUp(client); got != "auth,servers" { // nothing else tells that the account works
		t.Errorf("after a good request: topics %q", got)
	}
	delete(want, "notion")
	if got := kept(); !maps.Equal(got, want) {
		t.Fatalf("after a good request: got %v, want %v", got, want)
	}
}
