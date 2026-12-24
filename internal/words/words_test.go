package words

import (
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
