package words

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWords(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct{ got, want string }{
		{Agent("agy"), "Antigravity"},
		{Agent("someday"), "someday"},
		{List(nil), ""},
		{List([]string{"notion"}), "notion"},
		{List([]string{"notion", "linear"}), "notion and linear"},
		{List([]string{"notion", "linear", "sentry"}), "notion, linear and sentry"},
		{Some([]string{"notion", "linear", "sentry"}), "notion, linear and sentry"},
		{Some([]string{"notion", "linear", "sentry", "figma", "github"}), "notion, linear, sentry and 2 more"},
		{Printable("no\x1b[2Jtion\u009b8m\u202e\r\n"), "no [2Jtion 8m   "},
		{Printable("설정 – “café” ✓"), "설정 – “café” ✓"},
		{Path(filepath.Join(home, "web-app")), "~/web-app"},
		{Path("$HOME/web-app"), "~/web-app"},
		{Path("/srv/web-app"), "/srv/web-app"},
		{ShellPath(filepath.Join(home, "web-app")), "~/web-app"},
		{ShellPath("/srv/my web-app's copy"), `'/srv/my web-app'\''s copy'`},
		{ShellPath("$HOME/my web-app"), "'" + home + "/my web-app'"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}

// The messages of Go name its own types and the states of its reader, and they differ between its
// versions.
func TestJSONMistake(t *testing.T) {
	for raw, want := range map[string]string{
		"{\n\"a\": \n}":         "line 3: a value is missing or needs double quotes",
		"{\n\"a\": 1,\n}":       "line 3: there is a comma too many",
		`{"a": [1,]}`:           "line 1: there is a comma too many",
		"{\n// mine\n\"a\": 1}": "line 2: a comment is not allowed in this file",
		`{a: 1}`:                "line 1: a name in double quotes is missing",
		`{"a" 1}`:               "line 1: a name has no : behind it",
		`{"a": 1 "b": 2}`:       "line 1: a comma or a } is missing",
		`{"a": [1 2]}`:          "line 1: a comma or a ] is missing",
		`{"a": 1} {"b": 2}`:     "line 1: there is something behind the last }",
		`{"a": "C:\dev"}`:       `line 1: a \ in a text needs a second one, as in C:\\tools`,
		"{\"a\": \"x\n\"}":      "line 1: a text has no \" at its end",
		`{"a": tru}`:            "line 1: a value is misspelled or needs double quotes",
		"{\n\"a\": 1":           "line 2: the file ends too early, so a } or ] is missing",
		"":                      "the file ends too early, so a } or ] is missing",
		"\ufeff{}":              "the file starts with a byte order mark (BOM), so save it as UTF-8 without one",
		"[]":                    "line 1: the file must start with {",
		"{\n\"servers\": []}":   "line 2: servers must not be a list",
		`{"servers": "notion"}`: "line 1: servers must not be a text",
	} {
		var doc struct {
			Servers map[string]string `json:"servers"`
		}
		if got := JSONMistake([]byte(raw), json.Unmarshal([]byte(raw), &doc)); got != want {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
	}
}

func TestFileError(t *testing.T) {
	dir := t.TempDir()
	closed := filepath.Join(dir, "closed.json")
	if err := os.WriteFile(closed, nil, 0); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		dir:                             "it is a folder and not a file",
		filepath.Join(dir, "gone.json"): "no such file or directory",
		closed:                          "your user may not read it",
	} {
		if _, err := os.ReadFile(path); err == nil && os.Getuid() == 0 {
			continue // root may read everything
		} else if got := FileError(err); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}
