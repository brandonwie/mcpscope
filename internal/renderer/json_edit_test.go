package renderer

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

func mustParse(t *testing.T, src string) *JSONDoc {
	t.Helper()
	d, err := ParseJSON([]byte(src))
	if err != nil {
		t.Fatalf("%v in %s", err, src)
	}
	return d
}

func TestJSONEditKeepsTheFileAsItIs(t *testing.T) {
	servers := []string{"mcpServers"}
	entry := map[string]any{"type": "http", "url": "http://x/?a&b"}
	for _, tc := range []struct {
		name, src, set, drop string
	}{
		{
			"two spaces and an odd order",
			"{\n  \"z\": 1.50,\n  \"mcpServers\": {\n    \"own\": { \"command\": \"a}\\\"{b\" }\n  },\n  \"a\": [1, 2]\n}\n",
			"{\n  \"z\": 1.50,\n  \"mcpServers\": {\n    \"own\": { \"command\": \"a}\\\"{b\" },\n    \"new\": {\n      \"type\": \"http\",\n      \"url\": \"http://x/?a&b\"\n    }\n  },\n  \"a\": [1, 2]\n}\n",
			"{\n  \"z\": 1.50,\n  \"mcpServers\": {},\n  \"a\": [1, 2]\n}\n",
		},
		{
			"tabs",
			"{\n\t\"mcpServers\": {\n\t\t\"own\": {}\n\t}\n}",
			"{\n\t\"mcpServers\": {\n\t\t\"own\": {},\n\t\t\"new\": {\n\t\t\t\"type\": \"http\",\n\t\t\t\"url\": \"http://x/?a&b\"\n\t\t}\n\t}\n}",
			"{\n\t\"mcpServers\": {}\n}",
		},
		{
			"one line",
			`{"mcpServers":{"own":{"command":"x"},"other":{}},"n":12345678901234567890}`,
			`{"mcpServers":{"own":{"command":"x"},"other":{},"new":{"type":"http","url":"http://x/?a&b"}},"n":12345678901234567890}`,
			`{"mcpServers":{"other":{}},"n":12345678901234567890}`,
		},
		{
			"line ends of Windows",
			"{\r\n  \"mcpServers\": {\r\n    \"own\": 1\r\n  }\r\n}\r\n",
			"{\r\n  \"mcpServers\": {\r\n    \"own\": 1,\r\n    \"new\": {\r\n      \"type\": \"http\",\r\n      \"url\": \"http://x/?a&b\"\r\n    }\r\n  }\r\n}\r\n",
			"{\r\n  \"mcpServers\": {}\r\n}\r\n",
		},
		{
			"no servers yet",
			"{\n    \"theme\": \"dark\"\n}\n",
			"{\n    \"theme\": \"dark\",\n    \"mcpServers\": {\n        \"new\": {\n            \"type\": \"http\",\n            \"url\": \"http://x/?a&b\"\n        }\n    }\n}\n",
			"{\n    \"theme\": \"dark\"\n}\n",
		},
		{
			"empty groups",
			"{\n  \"mcpServers\": {}\n}\n",
			"{\n  \"mcpServers\": {\n    \"new\": {\n      \"type\": \"http\",\n      \"url\": \"http://x/?a&b\"\n    }\n  }\n}\n",
			"{\n  \"mcpServers\": {}\n}\n",
		},
		{
			"an empty file",
			"",
			"{\n  \"mcpServers\": {\n    \"new\": {\n      \"type\": \"http\",\n      \"url\": \"http://x/?a&b\"\n    }\n  }\n}\n",
			"{}\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := mustParse(t, tc.src)
			before := string(d.Bytes())
			made, err := d.Set(servers, "new", entry)
			if err != nil || string(d.Bytes()) != tc.set {
				t.Fatalf("set: %v\n%q\nwant\n%q", err, d.Bytes(), tc.set)
			}
			if !d.Drop(servers, "new") {
				t.Fatal("the new entry is not there")
			}
			d.DropEmpty(servers, made)
			if string(d.Bytes()) != before {
				t.Fatalf("taking the entry out again left\n%q\nwant\n%q", d.Bytes(), before)
			}
			if d.Drop(servers, "own"); string(d.Bytes()) != tc.drop {
				t.Fatalf("drop:\n%q\nwant\n%q", d.Bytes(), tc.drop)
			}
		})
	}
}

func TestJSONEditPutsAnEntryBackInItsPlace(t *testing.T) {
	src := "{\n  \"mcpServers\": {\n    \"a\": {\"url\": 1},\n    \"b\": {\n      \"url\": 2\n    },\n    \"c\": 3\n  }\n}\n"
	path := []string{"mcpServers"}
	order, values, err := mustParse(t, src).Entries(path...)
	if err != nil || strings.Join(order, "") != "abc" {
		t.Fatal(order, err)
	}
	for _, name := range order {
		d := mustParse(t, src)
		d.Drop(path, name)
		if _, err := d.Set(path, name, values[name], order...); err != nil || string(d.Bytes()) != src {
			t.Errorf("%s did not come back as it was: %v\n%s", name, err, d.Bytes())
		}
	}
	// In a file with another layout the entry takes that layout.
	d := mustParse(t, `{"mcpServers":{"c":3}}`)
	if _, err := d.Set(path, "b", values["b"], order...); err != nil || string(d.Bytes()) != `{"mcpServers":{"b":{"url":2},"c":3}}` {
		t.Errorf("%v %s", err, d.Bytes())
	}
}

func TestJSONEditRefusesWhatItCannotEdit(t *testing.T) {
	for _, src := range []string{"{\n // note\n}", "[1]", `{"a":1,}`, "nothing"} {
		if _, err := ParseJSON([]byte(src)); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	d := mustParse(t, `{"mcpServers":["x"],"none":null,"twice":1,"twice":2}`)
	if _, err := d.Set([]string{"mcpServers"}, "a", 1); err == nil {
		t.Error("wrote into a list")
	}
	if made, err := d.Set([]string{"none"}, "a", 1); err != nil || made != 1 {
		t.Error(made, err)
	}
	if !d.Drop(nil, "twice") || string(d.Bytes()) != `{"mcpServers":["x"],"none":{"a":1},"twice":1}` {
		t.Errorf("not the last one left: %s", d.Bytes())
	}
	if !d.Drop(nil, "twice") || d.Drop(nil, "twice") || string(d.Bytes()) != `{"mcpServers":["x"],"none":{"a":1}}` {
		t.Errorf("%s", d.Bytes())
	}
	d = mustParse(t, `{"mcp":{"servers":{"a":1}},"mcp":{"servers":{}}}`)
	if d.DropEmpty([]string{"mcp", "servers"}, 2); string(d.Bytes()) != `{"mcp":{"servers":{"a":1}}}` {
		t.Errorf("a group that is not empty is gone: %s", d.Bytes())
	}
}

// Any edit must mean the same as the edit of the decoded value, whatever the layout is.
func TestJSONEditMatchesTheDecodedValue(t *testing.T) {
	rnd := rand.New(rand.NewSource(4))
	keys := []string{"a", "b c", "é\n", `q"\`, "}", "mcpServers"}
	var value func(depth int) any
	value = func(depth int) any {
		switch n := rnd.Intn(7); {
		case n < 3 && depth > 0:
			obj := map[string]any{}
			for range rnd.Intn(4) {
				obj[keys[rnd.Intn(len(keys))]] = value(depth - 1)
			}
			return obj
		case n == 3 && depth > 0:
			return []any{value(depth - 1), "],}"}
		case n == 4:
			return "{\"text\": [\\"
		case n == 5:
			return true
		default:
			return -1.5e10
		}
	}
	for i := range 3000 {
		doc := map[string]any{"mcpServers": map[string]any{}}
		for range rnd.Intn(4) {
			doc[keys[rnd.Intn(len(keys))]] = value(3)
		}
		raw, _ := json.MarshalIndent(doc, "", []string{"", " ", "\t"}[i%3])
		if i%2 == 0 {
			raw, _ = json.Marshal(doc)
		}
		d := mustParse(t, string(raw))
		path := []string{keys[rnd.Intn(len(keys))], keys[rnd.Intn(len(keys))]}[:rnd.Intn(3)]
		key, val, drop := keys[rnd.Intn(len(keys))], value(2), rnd.Intn(2) == 0

		target, blocked := doc, false
		for _, part := range path {
			next, isObject := target[part].(map[string]any)
			if _, there := target[part]; there && !isObject {
				blocked = true
				break
			} else if !there {
				next = map[string]any{}
				if !drop {
					target[part] = next
				}
			}
			target = next
		}
		if drop {
			d.Drop(path, key)
			delete(target, key)
		} else if _, err := d.Set(path, key, val); (err != nil) != blocked {
			t.Fatalf("%s: set %v %q: %v", raw, path, key, err)
		} else if !blocked {
			target[key] = val
		}
		if blocked {
			continue
		}
		var got any
		if err := json.Unmarshal(d.Bytes(), &got); err != nil {
			t.Fatalf("%v in %s", err, d.Bytes())
		}
		if want := roundTrip(doc); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s\n%v %q drop=%v\ngot  %v\nwant %v", raw, path, key, drop, got, fmt.Sprint(want))
		}
	}
}

func roundTrip(v any) (out any) {
	raw, _ := json.Marshal(v)
	_ = json.Unmarshal(raw, &out)
	return out
}

// A whole group can be there twice too. A disconnect took both of them, also the one that MCPScope never wrote into.
func TestCleanLeavesAGroupWithTheSameName(t *testing.T) {
	r := newSharedRepo(t)
	const draft = `"mcpServers": {"figma": {"command": "my-figma"}}`
	files := map[string]string{".mcp.json": `{` + draft + `, "mcpServers": null}`, OpenCodeConfigRel: `{"mcp": {"servers": {"figma": {}}}, "mcp": {"timeout": 5}}`}
	for rel, text := range files {
		r.write(rel, text)
	}
	r.render(Options{})
	r.write(agyConfig, strings.Replace(r.read(agyConfig), "{", `{"_comment": "mine", `+draft+`,`, 1))
	r.clean()
	files[".mcp.json"] = `{` + draft + `}`
	for rel, want := range files {
		if text := r.read(rel); text != want {
			t.Errorf("%s after the clean:\n%s", rel, text)
		}
	}
	if text := r.read(agyConfig); !strings.Contains(text, `"mine"`) || !strings.Contains(text, draft) || strings.Contains(text, marker) {
		t.Errorf("%s after the clean:\n%s", agyConfig, text)
	}
}

// The other way round, an agent does not see the entry of MCPScope. Then a disconnect said that the file is clean, and
// the access token was still in it. It can also be somewhere else, for example in a comment.
func TestCleanSaysWhereTheTokenIsLeft(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	entry := regexp.MustCompile(`(?s)"notion": \{.*?\n    \}`)
	r.write(".mcp.json", entry.ReplaceAllString(r.read(".mcp.json"), `$0, "notion": {"command": "my-notion"}`))
	r.write(".codex/config.toml", strings.ReplaceAll(r.read(".codex/config.toml"), "http_headers", "# http_headers"))
	want := map[string]string{}
	for _, rel := range []string{".mcp.json", ".codex/config.toml"} {
		at := strings.Index(r.read(rel), "Bearer ")
		if rel == ".mcp.json" {
			at = strings.LastIndex(r.read(rel), "Bearer ")
		}
		want[rel] = r.read(rel)[at:][:len("Bearer ")+64]
	}
	rep := r.clean()
	for rel, token := range want {
		lines := strings.Split(r.read(rel), "\n")
		at := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, token) })
		if left := r.leftIn(rep, rel); at < 0 || !strings.HasPrefix(left, fmt.Sprintf("line %d still has the access token of MCPScope", at+1)) {
			t.Errorf("%s: %q\n%s", rel, left, r.read(rel))
		}
	}
	if files := r.shown(r.dir); len(files) > 0 {
		t.Errorf("Git sees the access token in %v", files)
	}
}

// leftIn returns what a report says about something that stays in a file.
func (r *sharedRepo) leftIn(rep *Report, rel string) string {
	for _, a := range rep.Actions {
		if a.Path == filepath.Join(r.dir, rel) && a.Status == "kept" {
			return a.Detail
		}
	}
	return ""
}

// Some programs on Windows put a byte order mark in front of a text. MCPScope refused such a file.
func TestAByteOrderMarkStaysInItsPlace(t *testing.T) {
	r := newSharedRepo(t)
	files := map[string]string{
		".mcp.json":          `{"mcpServers": {"figma": {"command": "my-figma"}}}`,
		".codex/config.toml": "model = \"gpt\"\r\n",
		agyConfig:            `{"mcpServers": {"figma": {"command": "my-figma"}}}`,
		OpenCodeConfigRel:    "",
	}
	for rel, text := range files {
		files[rel] = "\ufeff" + text
		r.write(rel, files[rel])
	}
	r.render(Options{})
	for rel, own := range files {
		text := r.read(rel)
		if !strings.HasPrefix(text, "\ufeff") || strings.Count(text, "\ufeff") != 1 || !strings.Contains(text, "/s/notion") || strings.Contains(own, "figma") && !strings.Contains(text, "my-figma") {
			t.Errorf("%s: %q", rel, text)
		}
		if entries, err := scanner.Entries(map[string]string{".codex/config.toml": "codex", OpenCodeConfigRel: "opencode"}[rel], []byte(text)); err != nil || entries["notion"] == nil {
			t.Errorf("%s: the scan finds %v, %v", rel, entries, err)
		}
	}
	if rep := r.render(Options{CheckOnly: true}); rep.Drifted {
		t.Errorf("not in its final state: %+v", rep)
	}
	r.clean()
	for rel, own := range files {
		if text := r.read(rel); text != own && !(own == "\ufeff" && text == "\ufeff{}\n") {
			t.Errorf("%s after the clean: %q, want %q", rel, text, own)
		}
	}
	if text, err := SetCodexTrust("\ufeffmodel = \"gpt\"\n", "/web-app", "trusted"); err != nil || !strings.HasPrefix(text, "\ufeffmodel = \"gpt\"\n") || !strings.Contains(text, `[projects."/web-app"]`) {
		t.Errorf("the settings of Codex: %q %v", text, err)
	}

	// A mark on a Codex file that MCPScope itself made stays at byte 0 without an extra blank line, and leaves with the file.
	r2 := newSharedRepo(t)
	r2.render(Options{})
	r2.write(".codex/config.toml", "\ufeff"+r2.read(".codex/config.toml"))
	r2.m = r2.changed(func(m *manifest.Manifest, repo *manifest.RepoConfig) {
		m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
		repo.Servers["linear"] = manifest.ServerToggle{Enabled: true}
	})
	r2.render(Options{})
	if text := r2.read(".codex/config.toml"); !strings.HasPrefix(text, "\ufeff# mcpscope-managed-mcp-ids-v1:") || strings.Count(text, "\ufeff") != 1 {
		t.Errorf("after render with a mark only: %q", text)
	}
	r2.clean()
	if _, err := os.Stat(filepath.Join(r2.dir, ".codex/config.toml")); !os.IsNotExist(err) {
		t.Errorf("the cleaned file stayed: %v (%q)", err, r2.read(".codex/config.toml"))
	}
}
