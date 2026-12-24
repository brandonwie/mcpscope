package manifest

import (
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
	secretNameRe = regexp.MustCompile(`(?:token|password|passwd|passphrase|passcode|secret|api-?keys?|bearer|authorization)$|` +
		`(?:^|-)(?:key|pass|pwd|pat|jwt|cookies?|credentials?)$|(?:secret|access|private|encryption)key$`)
	// These end like the names above, but no credential follows them.
	plainNameRe = regexp.MustCompile(`^(?:no|without|skip|disable|require|ask|prompt)-|` +
		`(?:^|-)(?:(?:max|page|pad|stop|eos|bos)-token|(?:public|primary|foreign|sort|partition|cache|group|project|issue|space)-key)$`)
	// A file can follow these. The key of an API is never a file, and it can begin with a slash.
	fileNameRe = regexp.MustCompile(`^(?:p|key)$|(?:^|-)(?:(?:tls|ssl|ssh|private|client|server|cert|signing|identity)-key|pwd|cookies?|credentials?)$`)
)

// These judge a value.
var (
	schemeRe    = regexp.MustCompile(`(?i)^(?:bearer|basic|digest|token)(?:\s+|$)`)
	referenceRe = regexp.MustCompile(`^(?:<[^<>]+>|\$[A-Z_][A-Z0-9_]*|\$?\{(?:env|file|input|command):[\w~./][^{}]*\}|\$\(.*)$`)
	filePathRe  = regexp.MustCompile(`^(?:~|\.{1,2}|\$HOME)?/[^+=]*$|^\.{1,2}$|\.(?:json|ya?ml|toml|env|pem|key|crt|p12|txt)$`)
	portRe      = regexp.MustCompile(`^(?:(?:[\d.]+|localhost|\[[\da-fA-F:]+\]):)?(?:\d{1,5}:)?\d{1,5}(?:/(?:tcp|udp))?$|^\d+(?:\.\d+){1,2}$`)
)

// These find a name with its value.
var (
	optionRe   = regexp.MustCompile(`^(?:--[A-Za-z][\w.-]*|-[A-Za-z]|-[a-z][a-z-]*)$`)
	scriptRe   = regexp.MustCompile(`^-[a-z]*c$`)
	wordRe     = regexp.MustCompile(`(?:[^\s"']|"[^"]*"|'[^']*')+`)
	variableRe = regexp.MustCompile(`(?s)^((?:--?[A-Za-z][\w-]*=)?)(-{0,2}[A-Za-z_][\w.-]*)=(.+)$`)
	headerRe   = regexp.MustCompile(`(?s)^((?:--?[A-Za-z][\w-]*=)?)([A-Za-z][\w-]*)(:\s*)(\S.*)$`)
	assignRe   = regexp.MustCompile(`(?:^|[\s;,:/"'({])(-{0,2}[A-Za-z_][\w.-]*)=`)
	jsonRe     = regexp.MustCompile(`"([^"\\]+)"(\s*:\s*)"((?:[^"\\]|\\.)*)"`)
	queryRe    = regexp.MustCompile(`([?&])([A-Za-z_][\w.-]*)=([^&#\s"'<>]+)`)
	authRe     = regexp.MustCompile(`(?i)([a-z_][\w.-]*)(["']?\s*[:=]\s*["']?)(?:bearer|basic|digest|token)\s+(\$?\{[^{}]*\}|[^\s"',}\]]+)`)
)

// A -p stands in front of a password, but these programs mean something else by it.
var (
	otherP      = []string{"npx", "npm", "pnpm", "yarn", "bunx", "bun", "uvx", "uv", "pipx", "pdm", "docker", "podman", "cargo", "dotnet", "node", "tsc", "mkdir"}
	subcommands = []string{"run", "exec", "x", "dlx", "tool"}
	// These want the password without a space: -psecret.
	joinedP = []string{"mysql", "mysqldump", "mysqladmin", "mariadb", "mariadb-dump", "sshpass"}
)

// RedactCommand masks the credentials of a command line, so that people can see what a command
// does. RedactText judges one argument at a time and would show the token in `--token abc`.
// What does not look like a credential stays readable, because somebody has to decide about the
// command. The bool reports whether anything was masked.
func RedactCommand(command string, args []string) (string, []string, bool) {
	words, found := redactWords(append([]string{command}, args...))
	if args == nil {
		return words[0], nil, found
	}
	return words[0], words[1:], found
}

func redactWords(words []string) ([]string, bool) {
	out, found := make([]string, len(words)), false
	for i := range words {
		masked, hit := redactWordAfter(words[:i], words[i])
		out[i], found = masked, found || hit
	}
	return out, found
}

// redactWordAfter judges a word together with the words in front of it.
func redactWordAfter(before []string, word string) (string, bool) {
	option := ""
	if last := len(before) - 1; last >= 0 {
		option = strings.Trim(before[last], ` "'`)
		if takesSecret(before[:last], option, word) {
			return redacted, true
		}
	}
	if start, ok := joinedPassword(before, word); ok {
		return start + redacted, true
	}
	// In -e "PASS=two words" and "--pass=two words" the value goes to the end. Other words with
	// spaces are command lines: the command itself, and the script after -c.
	if strings.HasPrefix(word, "-") || optionRe.MatchString(option) && !scriptRe.MatchString(option) {
		if m := variableRe.FindStringSubmatch(word); m != nil && secretName(m[2]) && !plainValue(m[2], m[3]) {
			return m[1] + m[2] + "=" + redacted, true
		}
	}
	return redactWord(word)
}

// takesSecret reports that value is the credential of the option in front of it.
func takesSecret(before []string, option, value string) bool {
	if !optionRe.MatchString(option) || optionRe.MatchString(value) || strings.HasPrefix(value, "--") {
		return false
	}
	if option == "-p" {
		return !plainP(before, value)
	}
	return secretName(option) && !plainValue(option, value)
}

// joinedPassword returns what stands in front of the password in -p=secret and -psecret.
func joinedPassword(before []string, word string) (start string, ok bool) {
	if value, ok := strings.CutPrefix(word, "-p="); ok {
		return "-p=", !plainP(before, value)
	}
	return "-p", len(word) > 2 && strings.HasPrefix(word, "-p") && slices.ContainsFunc(before, func(w string) bool {
		return slices.Contains(joinedP, path.Base(w))
	})
}

// plainP reports that value does not follow the -p for a password, but the one for a port, a
// folder, a package or a version. An option belongs to the last program or package in front of it.
func plainP(before []string, value string) bool {
	if portRe.MatchString(value) || plainValue("p", value) {
		return true
	}
	for _, word := range slices.Backward(before) {
		if !strings.HasPrefix(word, "-") && !slices.Contains(subcommands, word) {
			return slices.Contains(otherP, path.Base(word))
		}
	}
	return false
}

// redactWord masks what a word gives away by itself: --token=abc, TOKEN=abc, "X-Auth-Key: abc",
// {"apiKey":"abc"}, and the same in a whole command line for a shell.
func redactWord(word string) (string, bool) {
	if inner, quote := unquote(word); quote != "" {
		inner, found := redactWord(inner)
		return quote + inner + quote, found
	}
	word, found := RedactText(word)
	word = jsonRe.ReplaceAllStringFunc(word, func(pair string) string {
		m := jsonRe.FindStringSubmatch(pair)
		if !secretName(m[1]) || plainValue(m[1], m[3]) {
			return pair
		}
		found = true
		return `"` + m[1] + `"` + m[2] + `"` + redacted + `"`
	})
	if m := headerRe.FindStringSubmatch(word); m != nil && secretName(m[2]) &&
		!plainValue(m[2], m[4]) && !IsSafeSecretRef(word[len(m[1]):]) {
		return m[1] + m[2] + m[3] + redacted, true
	}
	redact := redactAssignment
	if spans := wordRe.FindAllStringIndex(word, 2); len(spans) > 1 {
		redact = redactLine
	}
	word, hit := redact(word)
	return word, found || hit
}

// unquote returns the quote character only when both ends of the word belong together.
func unquote(word string) (inner, quote string) {
	if len(word) < 2 || word[0] != '"' && word[0] != '\'' {
		return word, ""
	}
	quote = word[:1]
	if inner = strings.TrimSuffix(word[1:], quote); inner == word[1:] || strings.Contains(inner, quote) {
		return word, ""
	}
	return inner, quote
}

// redactLine judges a command line for a shell word by word and keeps the space between them.
func redactLine(line string) (string, bool) {
	spans := wordRe.FindAllStringIndex(line, -1)
	words := make([]string, len(spans))
	for i, s := range spans {
		words[i] = line[s[0]:s[1]]
	}
	words, found := redactWords(words)
	var out strings.Builder
	end := 0
	for i, s := range spans {
		out.WriteString(line[end:s[0]] + words[i])
		end = s[1]
	}
	return out.String() + line[end:], found
}

// redactAssignment masks the value after the first name that looks secret, to the end of the
// word: a password can hold any character.
func redactAssignment(word string) (string, bool) {
	for done := 0; ; {
		loc := assignRe.FindStringSubmatchIndex(word[done:])
		if loc == nil {
			return word, false
		}
		name := word[done+loc[2] : done+loc[3]]
		done += loc[1]
		if secretName(name) && !plainValue(name, word[done:]) {
			return word[:done] + redacted, true
		}
	}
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
	value = schemeRe.ReplaceAllString(strings.Trim(value, `"'`), "")
	return value == redacted || safePlaceholderValues[strings.ToLower(value)] || IsSafeSecretRef(value) ||
		referenceRe.MatchString(value) || fileNameRe.MatchString(kebab(name)) && filePathRe.MatchString(value)
}

func kebab(name string) string {
	name = camelRe.ReplaceAllString(strings.TrimLeft(name, "-"), "$1-$2")
	return strings.NewReplacer("_", "-", ".", "-").Replace(strings.ToLower(name))
}
