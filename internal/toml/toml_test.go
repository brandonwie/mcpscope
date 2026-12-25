package toml

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	for name, c := range map[string]struct{ src, want string }{
		"empty":              {"", `{}`},
		"only a comment":     {"# nothing here", `{}`},
		"values":             {"a = \"x\"\nb = true\nc = false\nd = 4_096\ne = -1.5e3\nf = 1979-05-27 07:32:00Z\ng = inf", `{"a":"x","b":true,"c":false,"d":"4_096","e":"-1.5e3","f":"1979-05-27 07:32:00Z","g":"inf"}`},
		"groups":             {"[mcp_servers.notion]\nurl = 'x'\n[mcp_servers.linear.env]\nA = 'y'", `{"mcp_servers":{"linear":{"env":{"A":"y"}},"notion":{"url":"x"}}}`},
		"names with quotes":  {"[mcp_servers.\"my server\"]\n'a.b' = 1", `{"mcp_servers":{"my server":{"a.b":"1"}}}`},
		"names with dots":    {"[ mcp_servers . notion ]\nenv . A = 'x'\nenv.B = 'y'", `{"mcp_servers":{"notion":{"env":{"A":"x","B":"y"}}}}`},
		"the group above":    {"[a.b]\nx = 1\n[a]\ny = 2", `{"a":{"b":{"x":"1"},"y":"2"}}`},
		"list of groups":     {"[[a]]\nx = 1\n[a.b]\nz = 3\n[[a]]\nx = 2", `{"a":[{"b":{"z":"3"},"x":"1"},{"x":"2"}]}`},
		"list in one line":   {`args = ["-y", 'a]b', "c#d",]`, `{"args":["-y","a]b","c#d"]}`},
		"list in more lines": {"args = [ # the package\n  \"-y\", # yes\n  \"notion-mcp\" ]\nb = [[1, 2], []]", `{"args":["-y","notion-mcp"],"b":[["1","2"],[]]}`},
		"group in one line":  {`env = { A = "x", "B" = 'y', c.d = "z" }`, `{"env":{"A":"x","B":"y","c":{"d":"z"}}}`},
		"comments":           {"[a] # one\nurl = \"https://mcp.example.com/#x\" # two\nenabled = false# three", `{"a":{"enabled":false,"url":"https://mcp.example.com/#x"}}`},
		"escapes":            {`a = "\"x\" \\ \t \u00e9 \U0001F600"`, `{"a":"\"x\" \\ \t é 😀"}`},
		"no escapes":         {`a = 'C:\tools'`, `{"a":"C:\\tools"}`},
		"three quotes":       {"a = \"\"\"\none\n\\\"two\\\" \\\n   three\"\"\"\"\nb = '''it's'''", `{"a":"one\n\"two\" three\"","b":"it's"}`},
		"a group in a text":  {"a = '''\n[mcp_servers.notion]\nurl = 'x'\n'''", `{"a":"[mcp_servers.notion]\nurl = 'x'\n"}`},
		"Windows lines":      {"\ufeff[a]\r\nx = 1\r\ny = [\r\n1,\r\n]\r\n", `{"a":{"x":"1","y":["1"]}}`},
	} {
		doc, err := Parse(c.src)
		got, _ := json.Marshal(doc)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %s, %v; want %s", name, got, err, c.want)
		}
	}
}

func TestParseNamesTheMistake(t *testing.T) {
	const secret = "hunter2horse"
	for src, want := range map[string]string{
		"a = 1\nargs = [\"-y\", \"notion-mcp\"\nenv = { KEY = \"" + secret + "\" }": "line 2: the list of args has no ] at its end, or a value in it needs quotes",
		"args = [\"-y\",\n\n[mcp_servers.linear]\nurl = \"x\"":                      "line 1: the list of args has no ] at its end, or a value in it needs quotes",
		"args = [":                              "line 1: the list of args has no ] at its end, or a value in it needs quotes",
		"env = { KEY = \"" + secret + "\"\n[a]": "line 1: the group env has no } at its end",
		"\nkey = \"" + secret + "\nb = 1":       "line 2: a text has no \" at its end",
		"key = '''" + secret + "\nb = 1":        "line 1: a text has no ''' at its end",
		"key = " + secret:                       "line 1: the value of key is missing or misspelled, or needs quotes",
		"url = https://mcp.example.com/mcp":     "line 1: the value of url is missing or misspelled, or needs quotes",
		"url =\nb = 1":                          "line 1: the value of url is missing or misspelled, or needs quotes",
		"url: \"x\"":                            "line 1: there is no = behind url",
		"url = \"x\" \"" + secret + "\"":        "line 1: there is something behind the value or the name",
		"= 1":                                   "line 1: a name is missing, or needs quotes",
		"[mcp_servers.notion\nurl = 1":          "line 1: the name of a group is not complete, or has no ] at its end",
		"[mcp_servers.]":                        "line 1: a name is missing, or needs quotes",
		"[a]\nurl = 1\n[b]\n[a]\nurl = 2":       "line 5: url is set twice",
		"a = 1\n[a.b]":                          "line 2: a is set twice",
		"a = 1\n[[a]]":                          "line 2: a is set twice",
		`command = "C:\tools\Users"`:            `line 1: a \ between double quotes needs a second one, as in C:\\tools`,
		"a = " + strings.Repeat("[", 1<<20):     "line 1: there are too many groups inside each other",
	} {
		doc, err := Parse(src)
		if doc != nil || err == nil || err.Error() != want {
			t.Errorf("%.60q: %v, %v; want %s", src, doc, err, want)
		}
	}
}

// Each line of a large file is read only once, also when a mistake stands at its start.
func TestParseIsFastForLargeFiles(t *testing.T) {
	start := time.Now()
	for _, src := range []string{
		"args = [" + strings.Repeat("\"a\", # b\n", 200_000),
		strings.Repeat("[[a]]\nb.c = [1, 2]\n", 50_000),
		"a = \"" + strings.Repeat(`\\`, 500_000) + "\"",
	} {
		Parse(src)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the files took %s", took)
	}
}
