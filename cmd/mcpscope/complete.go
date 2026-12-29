package main

import (
	"embed"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

//go:embed completions
var completionScripts embed.FS

func setupCompletion(*flag.FlagSet) action {
	return func(args []string) error {
		script, err := completionScripts.ReadFile("completions/mcpscope." + args[0])
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(script)
		return err
	}
}

// effects are what --confirm takes, by command.
var effects = map[string][]string{
	"adopt": {"worktree", "untrack", "prune"}, "add-repo": {"worktree"}, "vault": {"sign-in"}, "backups": {"delete", "lost"},
}

// candidate is a word that can stand at the cursor, with a short text about it.
type candidate struct{ word, about string }

// files asks the shell to add the names of files.
var files = candidate{word: ":files"}

// printCandidates answers the completion scripts. words are the words after "mcpscope", and
// the last one is the unfinished one, often empty. The scripts pick the words that match it.
// A shell runs this for each Tab, so it reads only the manifest and never fails.
func printCandidates(words []string) error {
	if len(words) == 0 {
		words = []string{""}
	}
	oneLine := strings.NewReplacer("\t", " ", "\n", " ")
	for _, c := range complete(words[:len(words)-1], words[len(words)-1]) {
		if c.about != "" {
			c.word += "\t" + oneLine.Replace(c.about)
		}
		fmt.Println(c.word)
	}
	return nil
}

func complete(before []string, word string) []candidate {
	if len(before) == 0 {
		if strings.HasPrefix(word, "-") {
			return []candidate{{"--help", "show all commands"}, {"--version", "show the version of this command"}}
		}
		return commandNames()
	}
	c, err := findCommand(before[0])
	if err != nil {
		return nil
	}
	fs, _ := c.flags()
	line := commandLine{command: c, flags: fs}
	waiting := line.read(before[1:])
	name, value, assigned := strings.Cut(strings.TrimLeft(word, "-"), "=")
	switch {
	case line.other:
		return []candidate{files}
	case waiting != nil:
		return line.flagValues(waiting, word)
	case strings.HasPrefix(word, "-") && assigned:
		f := fs.Lookup(name)
		if f == nil {
			return nil
		}
		return prefixed(strings.TrimSuffix(word, value), line.flagValues(f, value))
	case strings.HasPrefix(word, "-"):
		return flagCandidates(fs)
	}
	if c.wraps { // only the person knows what stands in front of the other command
		return nil
	}
	want := placeholders(c.args)
	i := len(line.args)
	if i >= len(want) {
		if len(want) == 0 || !want[len(want)-1].many {
			return nil
		}
		i = len(want) - 1
	}
	return line.values(want[i].name, want[i].choices, word)
}

// commandLine is what stands before the cursor.
type commandLine struct {
	command command
	flags   *flag.FlagSet
	args    []string
	other   bool // the cursor is in the command line that this command wraps
}

// read sorts the words into flags and arguments. It returns the flag that waits for its
// value, if the last word was one.
func (l *commandLine) read(words []string) (waiting *flag.Flag) {
	for _, w := range words {
		name, value, assigned := strings.Cut(strings.TrimLeft(w, "-"), "=")
		f := l.flags.Lookup(name)
		switch {
		case waiting != nil:
			_ = waiting.Value.Set(w)
			waiting = nil
		case w == "--" && l.command.wraps:
			l.other = true
			return nil
		case !strings.HasPrefix(w, "-") || w == "-":
			l.args = append(l.args, w)
		case f == nil:
		case isSwitch(f) && !assigned:
			_ = f.Value.Set("true")
		case assigned:
			_ = f.Value.Set(value)
		default:
			waiting = f
		}
	}
	return waiting
}

// has reports whether a flag stands on the line with a value.
func (l *commandLine) has(name string) bool {
	f := l.flags.Lookup(name)
	return f != nil && f.Value.String() != f.DefValue
}

func (l *commandLine) flagValues(f *flag.Flag, word string) []candidate {
	kind, _ := flag.UnquoteUsage(f)
	var choices []string
	if strings.Contains(kind, "|") {
		choices = strings.Split(kind, "|")
	}
	if kind == "name" { // a new name, not one that exists
		return nil
	}
	return l.values(kind, choices, word)
}

// values lists what fits a placeholder of the usage text.
func (l *commandLine) values(kind string, choices []string, word string) []candidate {
	if kind == "name" { // of what the section before it shows
		switch l.args[0] {
		case "global", "servers", "activity":
			kind = "server"
		case "repos":
			kind = "repo"
		}
	}
	switch kind {
	case "command":
		return commandNames()
	case "server":
		return l.servers()
	case "servers":
		return listed(word, l.servers())
	case "repo":
		if strings.ContainsAny(word, "/.~") {
			return []candidate{files}
		}
		return l.repos()
	case "agents":
		var out []candidate
		for _, id := range allAgents {
			out = append(out, candidate{id, agentName(id)})
		}
		return listed(word, out)
	case "agent":
		return slices.DeleteFunc(l.values("agents", nil, word), func(c candidate) bool { return slices.Contains(l.args, c.word) })
	case "effect", "effects":
		var out []candidate
		for _, effect := range effects[l.command.name] {
			out = append(out, candidate{word: effect})
		}
		return listed(word, out)
	case "backup-id":
		return l.backups()
	case "age":
		return []candidate{{"7d", "a week"}, {"30d", "a month"}, {"90d", "three months"}}
	case "file", "folder", "repo-folder", "b3-manifest":
		return []candidate{files}
	}
	out := make([]candidate, len(choices))
	for i, choice := range choices {
		out[i].word = choice
	}
	return out
}

func (l *commandLine) manifest() *manifest.Manifest {
	path := manifest.DefaultManifestPath()
	if f := l.flags.Lookup("manifest"); f != nil {
		path = f.Value.String()
	}
	if full, err := manifest.ExpandHome(path); err == nil {
		path = full
	}
	m, err := manifest.Load(path)
	if err != nil {
		return newManifest()
	}
	return m
}

func (l *commandLine) servers() []candidate {
	m := l.manifest()
	var out []candidate
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		srv := m.Servers[name]
		about := failure.Address(srv.URL)
		if srv.Transport == "stdio" {
			about = "local"
		}
		out = append(out, candidate{name, about})
	}
	return out
}

func (l *commandLine) repos() []candidate {
	m := l.manifest()
	var out []candidate
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		out = append(out, candidate{slug, tilde(m.Repos[slug].Path)})
	}
	return out
}

// backups lists the backups that are not on the line yet, the newest first. After --last or --older-than
// the commands take none.
func (l *commandLine) backups() []candidate {
	if len(l.args) > 0 && l.args[0] == "list" || l.has("last") || l.has("older-than") {
		return nil
	}
	dir := manifest.DefaultStateDir()
	if f := l.flags.Lookup("state-dir"); f != nil {
		dir = f.Value.String()
	}
	if full, err := manifest.ExpandHome(dir); err == nil {
		dir = full
	}
	list, _ := migrate.ListBackups(dir)
	var out []candidate
	for _, b := range list {
		if !slices.Contains(l.args, b.ID) {
			out = append(out, candidate{b.ID, localTime(b.CreatedAt) + ", " + changeOf(b, list)})
		}
	}
	return out
}

func commandNames() []candidate {
	var out []candidate
	for _, g := range commandTable() {
		for _, c := range g.listed() {
			out = append(out, candidate{c.name, c.summary})
		}
	}
	return out
}

func flagCandidates(fs *flag.FlagSet) []candidate {
	var out []candidate
	fs.VisitAll(func(f *flag.Flag) {
		_, usage := flag.UnquoteUsage(f)
		out = append(out, candidate{"--" + f.Name, usage})
	})
	return append(out, candidate{"--help", "show the flags and an example"})
}

// listed completes the last item of a list such as notion,linear.
func listed(word string, items []candidate) []candidate {
	done := word[:strings.LastIndex(word, ",")+1]
	taken := strings.Split(done, ",")
	return prefixed(done, slices.DeleteFunc(items, func(c candidate) bool { return slices.Contains(taken, c.word) }))
}

func prefixed(prefix string, items []candidate) []candidate {
	for i := range items {
		if items[i] != files {
			items[i].word = prefix + items[i].word
		}
	}
	return items
}
