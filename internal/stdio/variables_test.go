package stdio

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestFillIn(t *testing.T) {
	outside := map[string]string{"FIGMA_KEY": "real-key", "HOME": "/home/me", "PATH": "/usr/bin", "EMPTY": ""}
	lookup := func(name string) (string, bool) { value, set := outside[name]; return value, set }
	for name, tc := range map[string]struct {
		command     []string
		env         map[string]string
		wantCommand []string
		wantEnv     map[string]string
		missing     string
	}{
		"nothing to do": {
			[]string{"npx", "-y", "$HOME", "{FIGMA_KEY}", "$5"}, map[string]string{"LOG_LEVEL": "debug"},
			[]string{"npx", "-y", "$HOME", "{FIGMA_KEY}", "$5"}, map[string]string{"LOG_LEVEL": "debug"}, "",
		},
		"a key": {
			[]string{"figma-mcp", "--header", "Authorization: Bearer ${FIGMA_KEY}", "${EMPTY}"}, map[string]string{"API_KEY": "${FIGMA_KEY}"},
			[]string{"figma-mcp", "--header", "Authorization: Bearer real-key", ""}, map[string]string{"API_KEY": "real-key"}, "",
		},
		"variables of the server itself": {
			[]string{"${ROOT}/figma-mcp", "${HEADER}"}, map[string]string{"HEADER": "Bearer ${TOKEN}", "TOKEN": "${FIGMA_KEY}", "ROOT": "${HOME}/bin", "PATH": "${ROOT}:${PATH}"},
			[]string{"/home/me/bin/figma-mcp", "Bearer real-key"}, map[string]string{"HEADER": "Bearer real-key", "TOKEN": "real-key", "ROOT": "/home/me/bin", "PATH": "/home/me/bin:/usr/bin"}, "",
		},
		"the script of a shell": {
			[]string{"env", "bash", "-o", "pipefail", "-lc", "for i in 1 2; do echo ${i}; done", "${HOME}"}, nil,
			[]string{"env", "bash", "-o", "pipefail", "-lc", "for i in 1 2; do echo ${i}; done", "/home/me"}, map[string]string{}, "",
		},
		"a variable that is not set": {[]string{"figma-mcp", "--token", "${SENTRY_KEY}"}, nil, nil, nil, "SENTRY_KEY"},
		"one in the environment":     {[]string{"figma-mcp"}, map[string]string{"A": "${B}", "B": "${LINEAR_KEY}"}, nil, nil, "LINEAR_KEY"},
		"a circle":                   {[]string{"figma-mcp"}, map[string]string{"A": "${B}", "B": "${A}"}, nil, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			before, env := slices.Clone(tc.command), maps.Clone(tc.env)
			command, filled, err := FillIn(tc.command, tc.env, lookup)
			if !reflect.DeepEqual(command, tc.wantCommand) || !maps.Equal(filled, tc.wantEnv) {
				t.Errorf("got %q and %q, want %q and %q", command, filled, tc.wantCommand, tc.wantEnv)
			}
			if tc.wantCommand == nil && (err == nil || !strings.Contains(err.Error(), "the environment variable "+tc.missing) || !strings.Contains(err.Error(), "is not set")) {
				t.Errorf("the error is %v, want one about %q", err, tc.missing)
			} else if tc.wantCommand != nil && err != nil {
				t.Error(err)
			}
			if !slices.Equal(tc.command, before) || !maps.Equal(tc.env, env) {
				t.Error("it changed the words of the caller")
			}
		})
	}
}

func TestVariables(t *testing.T) {
	got := Variables([]string{"figma-mcp", "${B}", "sh", "-c", "echo ${A} ${B}"}, map[string]string{"C": "${D}", "D": "1", "PATH": "/opt:${PATH}"})
	if want := []string{"A", "B", "PATH"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := Variables([]string{"figma-mcp"}, nil); len(got) > 0 {
		t.Errorf("got %q", got)
	}
}
