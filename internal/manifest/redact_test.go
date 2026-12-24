package manifest

import (
	"slices"
	"strings"
	"testing"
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
	got, found := RedactText("https://mcp.example.com/mcp?team=web&exaApiKey=abc123&page=2")
	if want := "https://mcp.example.com/mcp?team=web&exaApiKey=[REDACTED]&page=2"; !found || got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// What is masked already stays as it is.
	for _, text := range []string{
		"password=[REDACTED]", "Authorization: [REDACTED]", "https://mcp.example.com/mcp?token=[REDACTED]",
		`{"Authorization": "Bearer ${NOTION_TOKEN}"}`,
	} {
		if got, found := RedactText(text); found || got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}
