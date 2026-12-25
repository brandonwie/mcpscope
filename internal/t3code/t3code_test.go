package t3code

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// write gives a home folder of the test the settings of T3 Code, and returns their file.
func write(t *testing.T, text string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("T3CODE_HOME", "")
	file := filepath.Join(home, ".t3", "userdata", "settings.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

const both = `{
  "disabledAgentMcpServers": ["linear", "sentry", "figma", "github"],
  "eagerMcpServers": ["sentry"],
  "mcpServers": {
    "notion": {"enabled": true, "transport": {"type": "http", "url": "https://notion.example.com/mcp", "headers": [{"name": "X-Key", "value": "not-for-anybody"}]}},
    "sentry": {"enabled": false, "transport": {"type": "http", "url": "https://sentry.example.com/mcp"}},
    "playwright": {"transport": {"type": "stdio", "command": "npx", "args": ["playwright-mcp"]}}
  },
  "projectSettingsOverrides": {
    "one": {"defaultRuntimeMode": "full-access", "mcpServers": {
      "figma": {"transport": {"type": "stdio", "command": "figma-mcp"}},
      "github": {"enabled": false},
      "notion": {"enabled": false}
    }},
    "two": {"mcpServers": {"sentry": {"enabled": true}, "docs": {"enabled": false, "transport": {"type": "http", "url": "https://docs.example.com/mcp"}}}},
    "three": {}
  }
}`

func TestOff(t *testing.T) {
	write(t, both)
	s := Read()
	for name, want := range map[string]bool{
		"linear": true,
		"github": true,  // the switch of a project is no server
		"sentry": false, // T3 Code has its own one, and that it is off there does not matter
		"figma":  false, // the same in a project
		"notion": false,
		"":       false,
	} {
		if got := s.Off(name); got != want {
			t.Errorf("%q is off: %v", name, got)
		}
	}
}

func TestOwn(t *testing.T) {
	write(t, both)
	s := Read()
	for name, want := range map[string]Server{
		"notion":     {Address: true}, // off in one project, and on in all others
		"playwright": {Command: true},
		"figma":      {Command: true, InProject: true},
		"sentry":     {Address: true, InProject: true}, // a project turns it on
		"linear":     {},
		"github":     {},
		"docs":       {}, // off in the only project that has it
	} {
		if got, ok := s.Own(name); got != want || ok != (want != Server{}) {
			t.Errorf("%s: %+v %v, not %+v", name, got, ok, want)
		}
	}
}

const byHand = `{
  // copied from the settings of other agents
  "mcpServers": {
    "notion": {"url": "https://notion.example.com/mcp", "headers": {"X-Key": "not-for-anybody"}},
    "linear": {"serverUrl": "https://linear.example.com/mcp", "disabled": true},
    "playwright": {"command": "npx", "args": ["playwright-mcp"], "disabled": true, "enabled": true}, /* on */
  },
  "projectSettingsOverrides": {"one": {"mcpServers": {"figma": {"command": "figma-mcp"}, "linear": {"enabled": true}}}},
  "disabledAgentMcpServers": ["notion", "figma", "github",],
}`

// T3 Code also takes servers in the form that other agents have, and comments.
func TestServersWrittenByHand(t *testing.T) {
	for _, start := range []string{"", "\ufeff"} {
		write(t, start+byHand)
		s := Read()
		for name, want := range map[string]Server{
			"notion":     {Address: true},
			"linear":     {Address: true, InProject: true}, // a project turns it on
			"playwright": {Command: true},
			"figma":      {Command: true, InProject: true},
			"github":     {},
		} {
			if got, ok := s.Own(name); got != want || ok != (want != Server{}) {
				t.Errorf("%s: %+v %v, not %+v", name, got, ok, want)
			}
			if got := s.Off(name); got != (name == "github") {
				t.Errorf("%s is off: %v", name, got)
			}
		}
	}
}

// Nothing that is odd about the file may become an error or a word about T3 Code.
func TestNothingToSay(t *testing.T) {
	for name, text := range map[string]string{
		"no JSON":             `{"disabledAgentMcpServers": ["linear"]`,
		"more than JSON":      both + "x",
		"a list":              `["linear"]`,
		"names of a kind":     `{"disabledAgentMcpServers": {"linear": true}}`,
		"a server is a text":  `{"disabledAgentMcpServers": ["linear"], "mcpServers": {"notion": "on"}}`,
		"a server is empty":   `{"disabledAgentMcpServers": ["linear"], "mcpServers": {"notion": {"enabled": true}}}`,
		"a switch is a text":  `{"disabledAgentMcpServers": ["linear"], "mcpServers": {"notion": {"enabled": "yes"}}}`,
		"projects are a list": `{"disabledAgentMcpServers": ["linear"], "projectSettingsOverrides": [1]}`,
		"empty":               "",
		"huge":                `{"disabledAgentMcpServers": ["linear"]}` + strings.Repeat(" ", maxSize),
	} {
		write(t, text)
		if s := Read(); s != nil || s.Off("linear") {
			t.Errorf("%s: %+v", name, s)
		}
	}
	file := write(t, both)
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	if s := Read(); s != nil && os.Getuid() != 0 {
		t.Errorf("without a permission: %+v", s)
	}
	for _, end := range []string{"settings.json", "", ".."} { // one thing after the other is gone
		if err := os.RemoveAll(filepath.Join(filepath.Dir(file), end)); err != nil {
			t.Fatal(err)
		}
		if s := Read(); s != nil {
			t.Errorf("without %q: %+v", end, s)
		}
	}
	if err := os.MkdirAll(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if s := Read(); s != nil {
		t.Errorf("a folder is no file: %+v", s)
	}
}

// A file without the keys is there, so doctor can say that it is fine.
func TestAFileWithoutServers(t *testing.T) {
	for _, text := range []string{"{}", `{"theme": "dark", "mcpServers": null}`} {
		write(t, text)
		if s := Read(); s == nil || s.Off("linear") {
			t.Errorf("%s: %+v", text, s)
		} else if own, ok := s.Own("linear"); ok {
			t.Errorf("%s has %+v", text, own)
		}
	}
}

func TestHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("T3CODE_HOME", "")
	if got := Home(); got != "" {
		t.Errorf("without T3 Code: %q", got)
	}
	for _, dir := range []string{".t3", "elsewhere"} {
		if err := os.Mkdir(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for set, want := range map[string]string{"": ".t3", "  ": ".t3", "~/elsewhere": "elsewhere", filepath.Join(home, "elsewhere"): "elsewhere", "~/gone": ""} {
		t.Setenv("T3CODE_HOME", set)
		if want != "" {
			want = filepath.Join(home, want)
		}
		if got := Home(); got != want {
			t.Errorf("T3CODE_HOME=%q leads to %q, not %q", set, got, want)
		}
	}
}

// What is read holds no value of the file, so that none can come into an output or a log.
func TestOnlyNamesAreRead(t *testing.T) {
	var look func(v reflect.Value)
	look = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if !v.IsNil() {
				look(v.Elem())
			}
		case reflect.Struct:
			for i := range v.NumField() {
				look(v.Field(i))
			}
		case reflect.Slice:
			for i := range v.Len() {
				look(v.Index(i))
			}
		case reflect.Map:
			for _, key := range v.MapKeys() {
				look(key)
				look(v.MapIndex(key))
			}
		case reflect.String:
			for _, value := range []string{"example.com", "X-Key", "not-for-anybody", "npx", "full-access"} {
				if strings.Contains(v.String(), value) {
					t.Errorf("it kept %q", v.String())
				}
			}
		}
	}
	for _, text := range []string{both, byHand} {
		write(t, text)
		look(reflect.ValueOf(Read()))
	}
}
