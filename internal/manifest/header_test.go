package manifest

import (
	"slices"
	"testing"
)

// The folder of an agent stood in an HTTP header as it is. Claude Code and OpenCode could not reach MCPScope from a
// folder with Korean letters in its path, and Codex started a command in the wrong worktree.
func TestAFolderInAHeader(t *testing.T) {
	for folder, want := range map[string]string{
		"/home/dev/web-app":            "/home/dev/web-app",
		"/home/dev/web app/(a) \"b\"~": "/home/dev/web app/(a) \"b\"~",
		"/home/dev/작업":                 "/home/dev/%EC%9E%91%EC%97%85",
		"/home/dev/Café":               "/home/dev/Caf%C3%A9",
		"/home/dev/Cafe\u0301":         "/home/dev/Cafe%CC%81",
		"/home/dev/100%":               "/home/dev/100%25",
		"/home/dev/web%20app":          "/home/dev/web%2520app",
		"/home/dev/web app  ":          "/home/dev/web app%20%20",
		"/home/dev/web\tapp\n\x7f":     "/home/dev/web%09app%0A%7F",
		"/home/dev/${HOME}/{env:A}{b}": "/home/dev/$%7BHOME}/%7Benv:A}{b}",
		"/home/dev/{file:a}":           "/home/dev/%7Bfile:a}",
		"":                             "",
	} {
		if got := InHeader(folder); got != want {
			t.Errorf("%q: %q, not %q", folder, got, want)
		}
		if got := HeaderFolders(want); got[0] != folder || slices.Contains(got, want) == false {
			t.Errorf("%q can mean %q", want, got)
		}
	}
	if got := HeaderFolders("/home/dev/100%"); !slices.Equal(got, []string{"/home/dev/100%"}) {
		t.Errorf("a percent sign alone: %q", got)
	}
}
