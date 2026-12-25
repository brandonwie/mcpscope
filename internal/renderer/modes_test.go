package renderer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Claude Code writes its settings all day. The check for that came before the new text was on the
// disk, which takes some milliseconds, and a change in this time was gone.
func TestTheLookAtTheFileComesLast(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	files := func() (names []string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			names = append(names, string(raw))
		}
		slices.Sort(names)
		return names
	}
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	err := writeFile(path, []byte("new"), 0o600, func() error {
		if got := files(); !slices.Equal(got, []string{"new", "old"}) {
			t.Errorf("the new text is not ready yet: %q", got)
		}
		return stop
	})
	if got := files(); !errors.Is(err, stop) || !slices.Equal(got, []string{"old"}) {
		t.Errorf("%q %v", got, err)
	}

	for _, c := range []struct {
		name, read string
		want       error
		text       string
	}{
		{"a file that changed", "older", ErrFileChanged, "old"},
		{"the same file", "old", nil, "new"},
	} {
		if err := ReplaceFile(path, []byte(c.read), []byte("new"), 0o600); !errors.Is(err, c.want) || !slices.Equal(files(), []string{c.text}) {
			t.Errorf("%s: %q %v", c.name, files(), err)
		}
	}
	if err := ReplaceFile(filepath.Join(dir, "other.json"), nil, []byte("made"), 0o600); err != nil {
		t.Error(err)
	}
	if err := ReplaceFile(filepath.Join(dir, "other.json"), nil, []byte("again"), 0o600); !errors.Is(err, ErrFileChanged) {
		t.Errorf("a file that came in between: %v", err)
	}
}
