package version

import (
	"runtime/debug"
	"testing"
)

func TestCommitFrom(t *testing.T) {
	rev := debug.BuildSetting{Key: "vcs.revision", Value: "0123456789abcdef0123"}
	for _, tc := range []struct {
		name string
		in   []debug.BuildSetting
		want string
	}{
		{"no VCS data", nil, ""},
		{"clean tree", []debug.BuildSetting{rev, {Key: "vcs.modified", Value: "false"}}, "0123456789ab"},
		{"changed tree", []debug.BuildSetting{rev, {Key: "vcs.modified", Value: "true"}}, "0123456789ab-dirty"},
	} {
		if got := commitFrom(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
