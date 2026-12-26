package manifest

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

const redacted = "[REDACTED]"

// These judge the name of an option, a variable, a header or a URL parameter. kebab writes
// GITHUB_TOKEN, --github-token and githubToken all as github-token.
var (
	camelRe      = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	secretNameRe = regexp.MustCompile(`(?:tokens?|passwords?|passwd|passphrases?|passcodes?|secrets?|api-?keys?|bearer|authorization|basic-auth)$|` +
		`(?:^|-)(?:key|pass|pwd|pat|jwt|cookies?|credentials?|creds)$|(?:secret|access|private|encryption)-?keys?$`)
	// These end like the names above, but no credential follows them.
	plainNameRe = regexp.MustCompile(`^(?:no|without|skip|disable|require|ask|prompt)-|` +
		`(?:^|-)(?:(?:max|page|pad|stop|eos|bos)-tokens?|(?:public|primary|foreign|sort|partition|cache|group|project|issue|space)-key)$`)
	// A file can follow these. The key of an API is never a file, and it can begin with a slash.
	fileNameRe = regexp.MustCompile(`^(?:p|key)$|(?:^|-)(?:(?:tls|ssl|ssh|private|client|server|cert|signing|identity)-key|pwd|cookies?|credentials?|creds|tokens|secrets|passwords)$`)
	// In a message, a colon often stands behind a word such as token: only these are surely names.
	messageNameRe = regexp.MustCompile(`(?:password|passwd|passphrase|secret|api-?key|access-token|auth-token|private-key|authorization)$`)
)

// These judge a value.
var (
	schemeRe = regexp.MustCompile(`(?i)^(?:bearer|basic|digest|token)(?:\s+|$)`)
	// The agent fills these in: ${NAME}, {env:NAME}, $NAME, $(command) and <your-key>. A ${NAME:-default}
	// shows its default.
	referenceRe = regexp.MustCompile(`\$?\{(?:(?:env|file|input|command):)?[\w~./-]+(?::?-)?\}|<[^<>]+>|\$[A-Z_][A-Z0-9_]*|\$\([^()]*\)?|\[REDACTED\]?`)
	variableRe  = regexp.MustCompile(`^[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+$`)
	numberRe    = regexp.MustCompile(`^\d+$`)
	filePathRe  = regexp.MustCompile(`^(?:~|\.{1,2}|\$HOME)?/[^+=]*$|^\.{1,2}$|\.(?:json|ya?ml|toml|env|pem|key|crt|p12|txt)$`)
	portRe      = regexp.MustCompile(`^(?:(?:[\d.]+|localhost|\[[\da-fA-F:]+\]):)?(?:\d{1,5}:)?\d{1,5}(?:/(?:tcp|udp))?$|^\d+(?:\.\d+){1,2}$`)
)

// RedactText masks the credentials in an address, in JSON, in settings or in a message, and leaves
// everything else as it is. The bool reports whether anything was masked.
func RedactText(text string) (string, bool) { return hide(text, secretsIn(text)) }

// RedactCommand masks the credentials of a command line, so that people can see what a command
// does. RedactText judges one argument at a time and would show the token in `--token abc`.
// What does not look like a credential stays readable, because somebody has to decide about the
// command. The bool reports whether anything was masked.
func RedactCommand(command string, args []string) (string, []string, bool) {
	var line commandLine
	found := false
	show := func(word string) string {
		shown, hidden := hide(word, append(line.secretsIn(word), secretsIn(word)...))
		found = found || hidden
		return shown
	}
	command = show(command)
	if args == nil {
		return command, nil, found
	}
	shown := make([]string, len(args))
	for i, arg := range args {
		shown[i] = show(arg)
	}
	return command, shown, found
}

// part is a part of a text that nobody may see. Each function below only finds such parts. So no
// rule hides a name that another one needs.
type part struct{ start, end int }

func hide(text string, parts []part) (string, bool) {
	slices.SortFunc(parts, func(a, b part) int { return a.start - b.start })
	var out strings.Builder
	done := 0
	for i, p := range parts {
		if i == 0 || p.start > done {
			out.WriteString(text[done:p.start] + redacted)
		}
		done = max(done, p.end)
	}
	return out.String() + text[done:], len(parts) > 0
}

// secretsIn finds what a text gives away by itself.
func secretsIn(text string) (found []part) {
	for _, known := range hardSecretPatterns {
		for _, loc := range known.FindAllStringIndex(text, -1) {
			found = append(found, part{loc[0], loc[1]})
		}
	}
	return append(append(found, logins(text)...), values(text)...)
}

var addressRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*)://`)

// logins finds what stands in front of the host in an address: a user with a password, a password
// alone (redis://:abc@host), or a token in place of the user of a website.
func logins(text string) (found []part) {
	for _, loc := range addressRe.FindAllStringSubmatchIndex(text, -1) {
		scheme, start := text[loc[2]:loc[3]], loc[1]
		login := loginOf(text[start:])
		user, password, _ := strings.Cut(login, ":")
		if password == "" && user != "git" && (strings.Contains(scheme, "http") || strings.HasPrefix(scheme, "ws")) {
			password = user
		}
		if !plainValue("password", password) {
			found = append(found, part{start, start + len(login)})
		}
	}
	return found
}

// loginOf returns what stands in front of the host of an address and its @, or "".
func loginOf(address string) string {
	address = address[:min(len(address), 1<<14)] // the longest tokens have a few thousand letters
	if end := strings.IndexAny(address, " \t\r\n\"'"); end >= 0 {
		address = address[:end]
	}
	host := address
	if end := strings.IndexAny(address, "/?#"); end >= 0 {
		host = address[:end]
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		return host[:at]
	}
	// In user:pass/word@host the password has a sign that should be written as %2F.
	if _, port, found := strings.Cut(host, ":"); found && !numberRe.MatchString(port) {
		if at := strings.Index(address, "@"); at >= 0 {
			return address[:at]
		}
	}
	return ""
}

var (
	// A name with the sign in front of its value: name=, "name": and, in JSON that is a text
	// itself, \"name\":
	nameRe  = regexp.MustCompile(`(-{0,2}[A-Za-z_][\w.%-]*)(\\*["'])?\s*([:=])[:=>]*\s*`)
	quoteRe = regexp.MustCompile(`^\\*["']`)
	// The texts in a list or a group stand in quotes: {"tokens": ["abc"]}
	groupRe     = regexp.MustCompile(`^[\[{][\s\w.,+\[{-]*\\*["']`)
	groupPartRe = regexp.MustCompile(`\\*["']|[\[\]{}]`)
	// A server can have any name itself. A group is about one when it says where the server is, and has only names that
	// the agents know in such an entry, or that hide their value themselves.
	serverPlaceRe = regexp.MustCompile(`^(?:command|url|serverUrl|httpUrl)$`)
	serverPartRe  = regexp.MustCompile(`^(?:type|transport|command|args|cwd|env|env_vars|environment|url|serverUrl|httpUrl|(?:env_)?(?:http_)?headers|headersHelper|` +
		`bearer_token_env_var|oauth|scopes|enabled|disabled|required|trust|description|timeout|(?:startup|tool)_timeout_(?:sec|ms)|` +
		`(?:enabled|disabled|exclude|include)_?[tT]ools|alwaysAllow|autoApprove)$`)
	// Other values end at a space. A password can hold a comma, but in ?token=abc&page=2 and in
	// {"token": 123, "page": 2} the next name begins.
	valueRe        = regexp.MustCompile(`^(?i:(?:bearer|basic|digest|token)\s+)?(?:<[^<>]*>|[^\s"'])+`)
	addressValueRe = regexp.MustCompile(`^(?i:(?:bearer|basic|digest|token)\s+)?(?:<[^<>]*>|[^\s"'&])+`)
	colonValueRe   = regexp.MustCompile(`^(?i:(?:bearer|basic|digest|token)\s+)?(?:\$?\{[^{}\s]*\}|<[^<>]*>|[^\s"',}\]])+`)
)

// values finds the values behind the names that secretName knows.
func values(text string) (found []part) {
	server := 0 // where the last group about a server ends. No other server is in it, so what looks like one is a secret
	for at := 0; ; {
		loc := nameRe.FindStringSubmatchIndex(text[at:])
		if loc == nil {
			return found
		}
		first, name := at+loc[2], text[at+loc[2]:at+loc[3]]
		inQuotes, colon := loc[4] >= 0, text[at+loc[6]] == ':'
		inAddress := first > 0 && strings.IndexByte("?&#;", text[first-1]) >= 0
		name = name[max(0, len(name)-200):] // the end of it tells enough, and each text in a list asks for it
		if decoded, err := url.PathUnescape(name); err == nil {
			name = decoded
		}
		if at += loc[1]; !secretName(name) {
			continue
		}
		rest, end := text[at:], 0
		switch quote := quoteRe.FindString(rest); {
		case quote != "":
			if end = endOfQuote(rest, quote); !plainValue(name, rest[len(quote):end]) {
				found = append(found, part{at + len(quote), at + end})
			}
		case groupRe.MatchString(rest) && secretNameRe.MatchString(kebab(name)):
			parts, all, aboutServer := textsInGroup(name, rest)
			if aboutServer && at >= server {
				server = at + all
				break // the names in it come next
			}
			if end = all; !inQuotes && len(parts) > 0 {
				parts = []part{{0, end}} // this is no JSON, so there can be more than texts
			}
			for _, p := range parts {
				found = append(found, part{at + p.start, at + p.end})
			}
		case inQuotes && (strings.HasPrefix(rest, "[") || strings.HasPrefix(rest, "{")):
			// The names in this group come next.
		case colon && !inQuotes && !messageNameRe.MatchString(kebab(name)) && !schemeRe.MatchString(rest):
			// In a message, a colon can stand behind any word.
		default:
			re := valueRe
			if colon {
				re = colonValueRe
			} else if inAddress {
				re = addressValueRe
			}
			value := re.FindString(rest)
			if end = len(value); !plainValue(name, value) && !IsSafeSecretRef(text[first:at+end]) {
				found = append(found, part{at, at + end})
			}
		}
		at += end
	}
}

// textsInGroup finds the texts in a list or a group with a secret name, where the group ends, and whether it is about a
// server.
func textsInGroup(name, group string) (found []part, end int, server bool) {
	other := false // it has a name that no server has
	for depth := 0; ; {
		loc := groupPartRe.FindStringIndex(group[end:])
		if loc == nil {
			return found, len(group), server && !other
		}
		start, sign := end+loc[0], group[end+loc[0]:end+loc[1]]
		end += loc[1]
		switch sign {
		case "[", "{":
			depth++
		case "]", "}":
			if depth--; depth == 0 {
				return found, end, server && !other
			}
		default:
			close := start + endOfQuote(group[start:], sign)
			text := part{end, close}
			end = min(close+len(sign), len(group))
			isName := strings.HasPrefix(strings.TrimLeft(group[end:], " \t\r\n"), ":")
			if word := group[text.start:text.end]; isName && depth == 1 {
				server, other = server || serverPlaceRe.MatchString(word), other || !serverPartRe.MatchString(word) && !secretName(word)
			}
			if !isName && !plainValue(name, group[text.start:text.end]) {
				found = append(found, text)
			}
		}
	}
}

// endOfQuote returns where the text ends that starts with quote. In JSON that is a text itself, each
// quote has backslashes in front of it, and a quote inside has more of them.
func endOfQuote(text, quote string) int {
	level, slashes := len(quote)-1, 0
	for i := len(quote); i < len(text); i++ {
		if text[i] == '\\' {
			slashes++
			continue
		}
		if text[i] == quote[level] && slashes%(2*level+2) == level {
			return i - level
		}
		slashes = 0
	}
	return len(text)
}

// commandLine is what the words so far say about the next one.
type commandLine struct {
	option  string // the word in front of it, if that is an option
	program string // the last program or package
	joinedP bool   // a program in front takes a password as -psecret
}

// These words are no program and no package.
var noProgramRe = regexp.MustCompile(`^(?:run|exec|x|dlx|tool)$|=|\.ya?ml$`)

// A -p stands in front of a password, but these programs mean something else by it.
var otherP = []string{"npx", "npm", "pnpm", "yarn", "bunx", "bun", "uvx", "uv", "pipx", "pdm", "docker", "podman", "compose",
	"docker-compose", "cargo", "dotnet", "node", "tsc", "mkdir", "codex", "claude", "gemini"}

// These want the password without a space.
var joinedP = []string{"mysql", "mysqldump", "mysqladmin", "mariadb", "mariadb-dump", "sshpass"}

func (l *commandLine) read(word string) {
	l.option = ""
	switch name := path.Base(word); {
	case strings.HasPrefix(word, "-"):
		l.option = word
	case !noProgramRe.MatchString(word):
		l.program, l.joinedP = name, l.joinedP || slices.Contains(joinedP, name)
	}
}

var (
	optionRe = regexp.MustCompile(`^(?:--[A-Za-z][\w.-]*|-[A-Za-z]|-[a-z]+(?:[A-Z][a-z0-9]+|[_-]+[a-z0-9]+)*)$`)
	// A token can begin with a dash too, so fewer words are surely an option and no value.
	surelyOptionRe = regexp.MustCompile(`^(?:--.*|-[A-Za-z]|-[a-z][a-z-]*)$`)
	scriptRe       = regexp.MustCompile(`^-[a-z]*c$`)
	assignmentRe   = regexp.MustCompile(`(?s)^(?:--?[A-Za-z][\w-]*=)?(-{0,2}[A-Za-z_][\w.-]*)=(.+)$`)
	headerRe       = regexp.MustCompile(`(?s)^(?:--?[A-Za-z][\w-]*=)?(([A-Za-z][\w-]*):\s*(\S.*))$`)
	assignRe       = regexp.MustCompile(`(?:^|[\s;,:/"'({])(-{0,2}[A-Za-z_][\w.-]*)=`)
	// The words of a shell. A backslash at the end of a line only joins two lines.
	shellWordRe = regexp.MustCompile(`(?:\\"[^"]*"|\\[^\r\n]|'[^']*'|"(?:\\(?s:.)|[^"\\])*"|[^\s\\"'])+`)
)

// secretsIn finds what a word gives away together with the words in front of it, or as a script.
func (l *commandLine) secretsIn(word string) []part {
	start, end := insideQuotes(word)
	word = word[:end]
	text := word[start:]
	defer func() { l.read(text) }()
	from := func(i int) []part { return []part{{start + i, end}} }
	if l.takesSecret(text) {
		return from(0)
	}
	if value, found := strings.CutPrefix(text, "-p="); found && !l.plainP(value) {
		return from(3)
	}
	if l.joinedP && len(text) > 2 && strings.HasPrefix(text, "-p") {
		return from(2)
	}
	if m := headerRe.FindStringSubmatchIndex(text); m != nil && !IsSafeSecretRef(text[m[2]:]) && holds(text[m[4]:m[5]], text[m[6]:]) {
		return from(m[6])
	}
	// In -e "PASS=two words" and "--pass=two words" the value goes to the end. Other texts with
	// spaces are command lines: the command itself, and the script after -c.
	if strings.HasPrefix(text, "-") || optionRe.MatchString(l.option) && !scriptRe.MatchString(l.option) {
		if m := assignmentRe.FindStringSubmatchIndex(text); m != nil && holds(text[m[2]:m[3]], text[m[4]:]) {
			return from(m[4])
		}
	}
	if words := shellWordRe.FindAllStringIndex(text, -1); len(words) > 1 && strings.ContainsAny(text, " \t\r\n") {
		var script commandLine
		var found []part
		for _, w := range words {
			for _, p := range script.secretsIn(text[w[0]:w[1]]) {
				found = append(found, part{start + w[0] + p.start, start + w[0] + p.end})
			}
		}
		return found
	}
	if value := assigned(text); value >= 0 {
		return from(value)
	}
	return nil
}

// takesSecret reports that value is the credential of the option in front of it.
func (l *commandLine) takesSecret(value string) bool {
	if !optionRe.MatchString(l.option) || surelyOptionRe.MatchString(value) {
		return false
	}
	switch l.option {
	case "-p":
		return !l.plainP(value)
	case "-u", "--user", "--auth": // me:password, but docker has 1000:1000 and node:node here
		user, password, _ := strings.Cut(value, ":")
		return user != password && !strings.HasPrefix(password, "//") && !numberRe.MatchString(password) && !plainValue("password", password)
	}
	return holds(l.option, value)
}

// plainP reports that value does not follow the -p for a password, but the one for a port, a
// folder, a package or a project.
func (l *commandLine) plainP(value string) bool {
	return portRe.MatchString(value) || plainValue("p", value) || slices.Contains(otherP, l.program)
}

// insideQuotes returns where the text of a word starts and ends, if quotes stand around all of it.
// The second quote can be missing.
func insideQuotes(word string) (start, end int) {
	quote := quoteRe.FindString(word)
	if quote == "" {
		return 0, len(word)
	}
	if end = endOfQuote(word, quote); end == len(word) || end+len(quote) == len(word) {
		return len(quote), end
	}
	return 0, len(word)
}

// assigned returns where the first value with a secret name starts, or -1. It goes to the end of the
// word, because a password can hold any character.
func assigned(word string) int {
	for at := 0; ; {
		loc := assignRe.FindStringSubmatchIndex(word[at:])
		if loc == nil {
			return -1
		}
		name := word[at+loc[2] : at+loc[3]]
		if at += loc[1]; !secretName(name) {
			continue
		}
		if plainValue(name, word[at:]) { // the rest is only a reference
			return -1
		}
		return at
	}
}

// holds reports that value is the credential with this name.
func holds(name, value string) bool { return secretName(name) && !plainValue(name, value) }

// HoldsSecret reports whether a header or a variable holds a credential itself, and not only a
// reference to one.
func HoldsSecret(name, value string) bool {
	_, found := RedactText(value)
	return found || holds(name, value)
}

// secretName judges the name in front of a value. Only the names of options begin with a dash.
// The others also hold a credential when CheckNoSecretsKeyValue refuses their name: AUTH=abc
// does, --auth oauth does not.
func secretName(name string) bool {
	words := kebab(name)
	return !plainNameRe.MatchString(words) &&
		(secretNameRe.MatchString(words) || !strings.HasPrefix(name, "-") && sensitiveKey.MatchString(name))
}

// plainValue reports that value is no credential, although the name in front of it looks secret.
func plainValue(name, value string) bool {
	value = schemeRe.ReplaceAllString(strings.Trim(value, "\\\"' \t\r\n"), "")
	name = kebab(name)
	switch own := strings.Trim(referenceRe.ReplaceAllString(value, ""), ":/()[]{}, "); {
	case safePlaceholderValues[strings.ToLower(own)], IsSafeSecretRef(value), variableRe.MatchString(value):
		return true
	case strings.HasSuffix(name, "s") && numberRe.MatchString(own): // a number of tokens
		return true
	}
	return fileNameRe.MatchString(name) && filePathRe.MatchString(value)
}

// IsReference reports that the value of a header or an address is not complete: the agent gets a
// part of it from somewhere else, as in "Bearer ${NAME}". MCPScope cannot know that part.
func IsReference(value string) bool {
	return HasSecretRefs(value) || referenceRe.MatchString(value)
}

func kebab(name string) string {
	name = camelRe.ReplaceAllString(strings.TrimLeft(name, "-"), "$1-$2")
	return strings.NewReplacer("_", "-", ".", "-").Replace(strings.ToLower(name))
}
