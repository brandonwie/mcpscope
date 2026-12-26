package manifest

import (
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Each secret is a made-up word, so that the test finds it wherever it is shown.
func TestRedactCommandMasksCredentials(t *testing.T) {
	const secret = "hunter2horse"
	for name, args := range map[string][]string{
		"option and value":        {"--token", secret},
		"option with a name":      {"--github-token", secret},
		"api key":                 {"--api-key", secret},
		"camel case":              {"--exaApiKey", secret},
		"password":                {"--password", secret},
		"secret":                  {"--client-secret", secret},
		"go style":                {"-token", secret},
		"short":                   {"-p", secret},
		"short after an option":   {"--host", "db.internal", "-p", secret},
		"short and joined":        {"-p=" + secret},
		"key":                     {"--key", secret},
		"two words":               {"--password", "blue " + secret},
		"two words in one":        {"--password=blue " + secret},
		"variable with two words": {"-e", "SSH_PASSPHRASE=blue " + secret},
		"basic":                   {"--header", "Authorization: Basic " + secret},
		"basic in a variable":     {"-e", "AUTH=Basic " + secret},
		"basic in a script":       {"-c", `curl -H "Authorization: Basic ` + secret + `" https://mcp.example.com`},
		"registry":                {"--//registry.example.com/:_authToken=" + secret},
		"option in one word":      {"--token=" + secret},
		"variable":                {"-e", "GITHUB_TOKEN=" + secret},
		"variable in one word":    {"--env=GITHUB_TOKEN=" + secret},
		"short variable":          {"-eDB_PASS=" + secret},
		"default of a variable":   {"--token", "${TOKEN:-" + secret + "}"},
		"header":                  {"--header", "X-Auth-Key: " + secret},
		"header in one word":      {"--header=X-Token: " + secret},
		"header without a space":  {"--header", "X-Token:" + secret},
		"json":                    {"--headers", `{"X-Token": "` + secret + `", "X-Team": "web"}`},
		"url":                     {"https://mcp.example.com/mcp?team=web&token=" + secret},
		"url with a password":     {"postgres://app:" + secret + "@db.internal/app"},
		"connection string":       {"Server=db.internal;Password=" + secret},
		"shell":                   {"-c", "exec server --token " + secret + " --port 80"},
		"shell with quotes":       {"-c", `exec server --token "` + secret + ` too" --port 80`},
		"shell with more quotes":  {"-c", `exec server "--token" "` + secret + `"`},
		"shell with a variable":   {"-c", "GITHUB_TOKEN=" + secret + " exec server"},
		"word with a space":       {"--token " + secret},
		"slash in front of a key": {"--api-key", "/" + secret},
		"camel case, one dash":    {"-apiKey", secret},
		"snake case, one dash":    {"-api_key", secret},
		"user and password":       {"--basic-auth", "me:" + secret},
		"password of a user":      {"-u", "me:" + secret},
		"url without a user":      {"--url", "redis://:" + secret + "@localhost:6379/0"},
		"url with @ in it":        {"postgresql://app:p@" + secret + "@localhost/web"},
		"url with / in it":        {"postgresql://app:p/" + secret + "@localhost/web"},
		"url with # in it":        {"postgresql://app:p#" + secret + "@localhost/web"},
		"url with only a token":   {"https://" + secret + "@mcp.example.com/mcp"},
		"token without password":  {"https://" + secret + ":@mcp.example.com/mcp"},
		"token for git":           {"git+https://" + secret + "@github.com/example/web-app.git"},
		"two urls":                {"https://mcp.example.com/@web,https://me:" + secret + "@mcp.example.com"},
		"fragment":                {"https://mcp.example.com/mcp#token=" + secret},
		"encoded name":            {"https://mcp.example.com/mcp?api%5Fkey=" + secret},
		"comma in a parameter":    {"https://mcp.example.com/mcp?token=a,b;" + secret},
		"json in quotes":          {"--config", `"{\"githubPersonalAccessToken\":\"` + secret + `\"}"`},
		"json in quotes in json":  {"--config", `"{\\\"apiKey\\\": \\\"a\\\\\\\"` + secret + `\\\"}"`},
		"json with a quote in it": {"--config", `{"apiKey": "a\"` + secret + `"}`},
		"json without an end":     {"--config", `{"apiKey": "` + secret},
		"json list":               {"--config", `{"tokens":["` + secret + `"], "team": "web"}`},
		"json group":              {"--config", `{"tokens": {"github": ["` + secret + `"]}}`},
		"json number":             {"--config", `{"password": 7` + `5318008, "x": "token=` + secret + `"}`},
		"python":                  {"--config", `{'api_key': '` + secret + `'}`},
		"javascript":              {"--config", `{apiKey: "` + secret + `"}`},
		"toml":                    {"--config", `api_key = "` + secret + `"`},
		"exported variable":       {"-c", "export PASSWORD='blue " + secret + " horse'; npx server"},
		"escaped spaces":          {"-c", `server --password blue\ ` + secret + ` --port 80`},
		"continued line":          {"-c", "server \\\n  --token \\\n  " + secret},
		"script in a script":      {"-c", `sh -c "server --token ` + secret + ` --name \"web app\""`},
		"header without quotes":   {"-c", "curl -H Authorization: Basic " + secret + " https://mcp.example.com"},
	} {
		command, got, found := RedactCommand("server", args)
		if text := strings.Join(got, " "); !found || strings.Contains(text, secret) || !strings.Contains(text, redacted) {
			t.Errorf("%s: %q is shown as %q (found %v)", name, args, got, found)
		}
		if command != "server" || len(got) != len(args) {
			t.Errorf("%s: %q became %q %q", name, args, command, got)
		}
	}

	for _, line := range []string{
		"server --token " + secret, "npx -y server -p " + secret, "sshpass -p " + secret + " ssh web server",
		"sshpass -p" + secret + " ssh web server", "docker exec db mysql -uroot -p" + secret,
	} {
		words := strings.Fields(line)
		_, args, inArgs := RedactCommand(words[0], words[1:])
		command, none, inCommand := RedactCommand(line, nil)
		if text := strings.Join(args, " ") + command; !inArgs || !inCommand || none != nil || strings.Contains(text, secret) {
			t.Errorf("%q is shown as %q and %q", line, args, command)
		}
	}
}

func TestRedactCommandKeepsWhatIsHarmless(t *testing.T) {
	for _, line := range []string{
		"npx -y -p @playwright/mcp playwright-mcp --headless",
		"npx -p=figma-mcp figma --port 3000",
		"pnpm dlx -p typescript tsc -p tsconfig.json",
		"docker run --rm -i -p 127.0.0.1:8080:80 -e GITHUB_TOKEN ghcr.io/example/github-mcp",
		"uvx -p 3.12 postgres-mcp --access-mode=restricted",
		"uv run -p python3.12 server.py",
		"node server.js -p 3000",
		"server -p ./data",
		"server --token ${TOKEN} --api-key $API_KEY --password <password> --secret {env:SECRET}",
		"server --key op://work/linear/key --dsn secret:/web-app/db --dsn=secret:/web-app/db",
		"server --token-file ~/.config/token --max-tokens 4096 --max-token 12 --tokenizer cl100k",
		"server --key ~/keys/server.key --tls-key=/etc/ssl/server.key --credentials ./credentials.json",
		"server --no-password --author me --keyboard us --monkey bars --public-key abc --project-key WEB",
		"server --password --verbose --token",
		"server --auth oauth --cookie none --secret=true",
		"mcp-remote https://mcp.example.com/mcp?project_key=WEB&page=2 --header X-Team:web",
		`server --headers {"X-Team":"web","Authorization":"${AUTH}"}`,
		"server --bind auth.internal:8080 --url https://mcp.example.com/mcp",
		"server PATH=/usr/bin NODE_ENV=production MONKEY=1",
		"docker compose -f compose.yaml -p web-app up", "docker-compose -p web-app up", "codex exec -p work",
		"docker run -u node:node -u 1000:1000 --auth oauth image",
		"npx @example/pkg@1.2.3 git+ssh://git@github.com/example/web-app.git git+https://git@github.com/example/web-app.git",
		"server https://mcp.example.com:8443/@web/app https://mcp.example.com/mcp?email=me@example.com ssh://deploy@db.internal",
		"server postgresql://app:{password}@localhost/web postgres://${USER}:${PASS}@localhost https://<token>@mcp.example.com",
		"server --secrets ./secrets.env --tokens 4096 --token-env GITHUB_TOKEN --key GITHUB_TOKEN --token ${TOKEN:-}",
		`server --config {"maxTokens":4096,"auth":{"type":"oauth"},"tokens":["${TOKEN}","{env:TOKEN}"],"X-Teams":"web"}`,
	} {
		words := strings.Fields(line)
		command, args, found := RedactCommand(words[0], words[1:])
		if found || command != words[0] || !slices.Equal(args, words[1:]) {
			t.Errorf("%q is shown as %q %q", line, command, args)
		}
	}
	for option, text := range map[string]string{
		"-c":       `cd ~/web-app  &&  mkdir -p logs; exec server --token "$(cat ~/.config/token)" 'don''t'`,
		"--header": "Authorization: Bearer ${NOTION_TOKEN}",
		"-H":       `{"Authorization": "Bearer {env:NOTION_TOKEN}"}`,
		"-e":       "GREETING=hello world",
	} {
		if _, args, found := RedactCommand("server", []string{option, text}); found || args[1] != text {
			t.Errorf("%q is shown as %q", text, args)
		}
	}
}

func TestRedactTextMasksKeysInAddresses(t *testing.T) {
	for text, want := range map[string]string{
		"https://mcp.example.com/mcp?team=web&exaApiKey=abc123&page=2": "https://mcp.example.com/mcp?team=web&exaApiKey=[REDACTED]&page=2",
		"postgres://app:abc123@db.internal/web":                        "postgres://[REDACTED]@db.internal/web",
		"redis://:abc123@localhost:6379/0":                             "redis://[REDACTED]@localhost:6379/0",
	} {
		if got, found := RedactText(text); !found || got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	// What is masked already stays as it is, and so does a reference.
	for _, text := range []string{
		"password=[REDACTED]", "Authorization: [REDACTED]", "https://mcp.example.com/mcp?token=[REDACTED]",
		`{"Authorization": "Bearer ${NOTION_TOKEN}"}`, "postgres://[REDACTED]@db.internal/web",
	} {
		if got, found := RedactText(text); found || got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}

// People read these messages to find a mistake, so only a credential may be missing.
func TestRedactTextInAMessage(t *testing.T) {
	for text, want := range map[string]string{
		"unauthorized: token=abc123 is not valid":             "unauthorized: token=[REDACTED] is not valid",
		`Get "https://abc123@mcp.example.com/mcp": EOF`:       `Get "https://[REDACTED]@mcp.example.com/mcp": EOF`,
		"login failed for api_key: abc123, try again":         "login failed for api_key: [REDACTED], try again",
		"got Authorization: Basic abc123, want Bearer":        "got Authorization: [REDACTED], want Bearer",
		"invalid token: expected a string":                    "invalid token: expected a string",
		"HTTP 401 auth: missing, see https://example.com/x":   "HTTP 401 auth: missing, see https://example.com/x",
		`the key "github" is unknown: no such entry (key=1s)`: `the key "github" is unknown: no such entry (key=[REDACTED]`,
	} {
		if got, _ := RedactText(text); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestHoldsSecret(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		want        bool
	}{
		{"Authorization", "Bearer ${NOTION_TOKEN}", false},
		{"Authorization", "Basic ${USER}:${PASS}", false},
		{"Authorization", "Bearer abc123", true},
		{"API_TOKEN", "{env:NOTION_TOKEN}", false},
		{"API_TOKEN", "${NOTION_TOKEN:-abc123}", true},
		{"API_TOKEN", "abc123", true},
		{"DATABASE_URL", "redis://:abc123@localhost", true},
		{"X-Team", "web", false},
	} {
		if got := HoldsSecret(tc.name, tc.value); got != tc.want {
			t.Errorf("%s: %s: got %v", tc.name, tc.value, got)
		}
	}
}

// Each word looked at all words in front of it, so an argument of 1 MB took two minutes. Groups in groups, and a list behind
// a long name, can do the same. A long text may take a bit more work than the same one in 32 parts. Only the work of this
// process counts, so it does not matter how fast or how busy the computer is.
func TestRedactCommandIsFastEnoughForLongArguments(t *testing.T) {
	worked := func() time.Duration {
		var used syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &used); err != nil {
			t.Fatal(err)
		}
		return time.Duration(used.Utime.Nano() + used.Stime.Nano())
	}
	work := func(begin, end string, size, times int) time.Duration {
		n, before := size/len(begin+end), worked()
		for range times {
			RedactCommand("server", []string{strings.Repeat(begin, n) + strings.Repeat(end, n)})
		}
		return worked() - before
	}
	for begin, end := range map[string]string{"-pa ": "", "-p=a ": "", "--token ": "", "token=\"a ": "", `"tokens":[`: "", "a://b:c/": "", `'"`: "", "\\\"": "",
		"--pa": `tokens=[\"`, `"tokens":{`: `,"command":1}`} {
		if parts, whole := work(begin, end, 1<<10, 32), work(begin, end, 1<<15, 1); whole > 8*parts {
			t.Errorf("%s: 32 KB took %v, and %v in 32 parts", begin, whole, parts)
		}
	}
}
