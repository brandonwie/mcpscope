package renderer

import (
	"strings"
	"testing"
)

const codexSettings = `# my settings
model = "gpt-5-codex"

[projects."/dev/api-server"] # with the team
trust_level = "trusted"

[tui]
notes = """
[projects."/dev/web-app"]
trust_level = "untrusted"
"""
`

func TestSetCodexTrust(t *testing.T) {
	const row = "[projects.\"/dev/web-app\"]\ntrust_level = \"trusted\"\n"
	for _, tc := range []struct{ name, before, after string }{
		{"an empty file", "", row},
		{"behind everything else", codexSettings, codexSettings + "\n" + row},
		{"without a last line break", `model = "gpt-5-codex"`, "model = \"gpt-5-codex\"\n\n" + row},
		{"behind an empty line", "model = \"gpt-5-codex\"\n\n", "model = \"gpt-5-codex\"\n\n" + row},
		{"next to others with dots", "projects.\"/dev/api-server\".trust_level = \"trusted\"\n", "projects.\"/dev/api-server\".trust_level = \"trusted\"\n\n" + row},
		{"in place of a no", "[projects.\"/dev/web-app\"]\ntrust_level = \"untrusted\" # for now\nnote = 1\n", "[projects.\"/dev/web-app\"]\ntrust_level = \"trusted\" # for now\nnote = 1\n"},
		{"in another notation", "[ projects . '/dev/web-app' ]\n  \"trust_level\"='untrusted'\n", "[ projects . '/dev/web-app' ]\n  \"trust_level\"=\"trusted\"\n"},
		{"with dots", "projects.\"/dev/web-app\".trust_level = \"untrusted\"\nmodel = \"gpt-5-codex\"\n", "projects.\"/dev/web-app\".trust_level = \"trusted\"\nmodel = \"gpt-5-codex\"\n"},
		{"below its group", "[projects]\n\"/dev/web-app\".trust_level = \"untrusted\"\n", "[projects]\n\"/dev/web-app\".trust_level = \"trusted\"\n"},
		{"an entry without a level", "[projects.\"/dev/web-app\"]\nnote = 1\n\n[tui]\n", "[projects.\"/dev/web-app\"]\ntrust_level = \"trusted\"\nnote = 1\n\n[tui]\n"},
		{"an entry at the end", "[projects.\"/dev/web-app\"]", row},
		{"it is there already", row + "\n[tui]\n", row + "\n[tui]\n"},
	} {
		got, err := SetCodexTrust(tc.before, "/dev/web-app", "trusted")
		if err != nil || got != tc.after {
			t.Errorf("%s: %v\n%s", tc.name, err, got)
		}
	}
}

// Codex would not start with a text that breaks the rules of TOML, so these stay as they are.
func TestSetCodexTrustLeavesOtherForms(t *testing.T) {
	for name, text := range map[string]string{
		"all in one line":         "projects = { \"/dev/web-app\" = { trust_level = \"untrusted\" } }\n",
		"others in one line":      "projects = { \"/dev/api-server\" = { trust_level = \"trusted\" } }\n",
		"the entry in one line":   "[projects]\n\"/dev/web-app\" = { trust_level = \"untrusted\" }\n",
		"other keys with dots":    "projects.\"/dev/web-app\".note = 1\n",
		"a list":                  "[[projects]]\npath = \"/dev/web-app\"\n",
		"twice":                   "[projects.\"/dev/web-app\"]\ntrust_level = \"untrusted\"\n[projects.\"/dev/web-app\"]\ntrust_level = \"untrusted\"\n",
		"a mistake":               "[projects.\"/dev/web-app\"\n",
		"a mistake somewhere":     "model = gpt\n",
		"a text without its end":  "model = \"gpt-5-codex\n",
		"a level that is no text": "[projects.\"/dev/web-app\"]\ntrust_level.now = \"untrusted\"\n",
	} {
		if got, err := SetCodexTrust(text, "/dev/web-app", "trusted"); err == nil {
			t.Errorf("%s became:\n%s", name, got)
		}
	}
}

// Codex and its owner can have changed the file in the meantime, and their part stays.
func TestSetCodexTrustGoesBack(t *testing.T) {
	const later = "\n[projects.\"/dev/docs-site\"]\ntrust_level = \"trusted\"\n"
	for _, folder := range []string{"/dev/web-app", `/dev/my "web\app"`, "/dev/웹 앱"} {
		for _, before := range []string{"", codexSettings, "[projects.\"/dev/api-server\"]\ntrust_level = \"trusted\"\n"} {
			text, err := SetCodexTrust(before, folder, "trusted")
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct{ now, want string }{{text, before}, {text + later, strings.TrimPrefix(before+later, "\n")}} {
				if got, err := SetCodexTrust(tc.now, folder, ""); err != nil || strings.TrimPrefix(got, "\n") != tc.want {
					t.Errorf("%s: %v\n%q, not\n%q", folder, err, got, tc.want)
				}
			}
		}
	}
	const refused = "[projects.\"/dev/web-app\"]\ntrust_level = \"untrusted\"\n"
	if text, err := SetCodexTrust(refused, "/dev/web-app", "trusted"); err != nil || text == refused {
		t.Errorf("%v: %s", err, text)
	} else if got, err := SetCodexTrust(text, "/dev/web-app", "untrusted"); err != nil || got != refused {
		t.Errorf("%v: %s", err, got)
	}
	const more = "[projects.\"/dev/web-app\"]\nnote = 1\ntrust_level = \"trusted\"\n"
	if got, err := SetCodexTrust(more, "/dev/web-app", ""); err != nil || got != "[projects.\"/dev/web-app\"]\nnote = 1\n" {
		t.Errorf("%v: %s", err, got)
	}
	if got, err := SetCodexTrust(codexSettings, "/dev/web-app", ""); err != nil || got != codexSettings {
		t.Errorf("%v: %s", err, got)
	}
}
