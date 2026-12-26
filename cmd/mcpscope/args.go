package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

// usageError is a wrong command line. It exits with 2, any other error with 1.
type usageError struct {
	msg  string
	help string // the usage line, added when the command is known
}

func (e *usageError) Error() string {
	if e.help == "" {
		return e.msg
	}
	return e.msg + "\n" + e.help
}

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// run parses args and does the work of the command.
func (c command) run(args []string) error {
	fs, do := c.flags()
	err := c.parse(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return c.printHelp()
	}
	if err == nil {
		err = do(fs.Args())
	}
	var wrong *usageError
	if errors.As(err, &wrong) {
		wrong.help = "Usage: " + c.usage() + "\nHelp:  mcpscope help " + c.name
	}
	return err
}

func (c command) flags() (*flag.FlagSet, action) {
	fs := flag.NewFlagSet(c.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard) // main prints the error, and printHelp prints the help
	return fs, c.setup(fs)
}

func (c command) parse(fs *flag.FlagSet, args []string) error {
	if !c.wraps {
		args = reorderFlags(args, valueFlags(fs))
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := c.checkEffects(fs); err != nil {
		return err
	}
	return checkArgs(placeholders(c.args), fs.Args())
}

// checkEffects refuses a --confirm that the command does not know. Without that, nobody notices a typing error when
// there is nothing to confirm.
func (c command) checkEffects(fs *flag.FlagSet) error {
	confirm := fs.Lookup("confirm")
	if confirm == nil {
		return nil
	}
	known := effects[c.name]
	for _, word := range splitList(confirm.Value.String()) {
		if !slices.Contains(known, word) {
			return usagef("--confirm does not know %q. It takes: %s%s", word, strings.Join(known, ", "), didYouMean(word, known))
		}
	}
	return nil
}

// oneOf returns the value that a command takes as its argument or with a flag. When both have one, it must be the same.
func oneOf(args []string, flagName, value string) (string, error) {
	if len(args) == 0 {
		return value, nil
	}
	if value != "" && value != args[0] {
		return "", usagef("give only one of %q and --%s %q", args[0], flagName, value)
	}
	return args[0], nil
}

// parseFlags also refuses an empty value, such as from a script whose variable is not set. It never means all of
// them, or the one around the current folder.
func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return err
	} else if err != nil {
		return flagError(fs, err)
	}
	var empty error
	fs.Visit(func(f *flag.Flag) {
		if empty == nil && !isSwitch(f) && len(splitList(f.Value.String())) == 0 {
			empty = usagef("--%s is empty. Give it a value, or leave it out", f.Name)
		}
	})
	return empty
}

func (c command) usage() string {
	usage := strings.TrimSpace("mcpscope " + c.name + " " + c.args)
	if fs, _ := c.flags(); len(flagNames(fs)) > 0 {
		if before, after, ok := strings.Cut(usage, " -- "); ok {
			return before + " [flags] -- " + after
		}
		usage += " [flags]"
	}
	return usage
}

// reorderFlags moves the flags before the arguments, because people also write them at the end.
func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		if name := strings.TrimLeft(a, "-"); !strings.Contains(name, "=") && valueFlags[name] {
			if i+1 == len(args) {
				return flags // with nothing after it, Parse reports the missing value
			}
			i++
			flags = append(flags, args[i])
		}
	}
	return append(append(flags, "--"), pos...)
}

func isSwitch(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

func valueFlags(fs *flag.FlagSet) map[string]bool {
	out := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) { out[f.Name] = !isSwitch(f) })
	return out
}

func flagNames(fs *flag.FlagSet) []string {
	var out []string
	fs.VisitAll(func(f *flag.Flag) { out = append(out, f.Name) })
	return out
}

// flagError rewrites the messages of the flag package, which name every flag with one dash.
func flagError(fs *flag.FlagSet, err error) error {
	msg := err.Error()
	if name, ok := strings.CutPrefix(msg, "flag provided but not defined: -"); ok {
		msg = "unknown flag --" + name
		if near := closest(name, flagNames(fs)); near != "" {
			msg += ". Did you mean --" + near + "?"
		}
	} else if name, ok := strings.CutPrefix(msg, "flag needs an argument: -"); ok {
		msg = "--" + name + " needs a value"
	} else if strings.HasPrefix(msg, "invalid boolean value ") { // it can be a key, so the error does not repeat it
		name, _, _ := strings.Cut(msg[strings.LastIndex(msg, " for -")+len(" for -"):], ":")
		msg = "--" + name + " takes no value"
	} else {
		msg = strings.NewReplacer(" for flag -", " for --", " for -", " for --").Replace(msg)
	}
	return usagef("%s", msg)
}

// placeholder is one argument in the usage text of a command.
type placeholder struct {
	name     string   // "server", or "on|off"
	choices  []string // the only words that fit, if the command knows them
	optional bool
	many     bool
	wrapped  bool // it is for another command, where an empty word can be right
}

func placeholders(usage string) []placeholder {
	var out []placeholder
	wrapped := false
	for _, word := range strings.Fields(usage) {
		if word == "--" {
			wrapped = true
			continue
		}
		word, many := strings.CutSuffix(word, "...")
		p := placeholder{name: strings.Trim(word, "<>[]"), optional: strings.HasPrefix(word, "["), many: many, wrapped: wrapped}
		if p.name == "section" {
			p.choices = appSections
		} else if strings.Contains(p.name, "|") {
			p.choices = strings.Split(p.name, "|")
		}
		out = append(out, p)
	}
	return out
}

func checkArgs(want []placeholder, got []string) error {
	for i, p := range want {
		if i >= len(got) {
			if p.optional {
				return nil
			}
			return usagef("missing <%s>", p.name)
		}
		words := got[i : i+1]
		if p.many {
			words = got[i:]
		}
		if !p.wrapped && slices.ContainsFunc(words, func(word string) bool { return strings.TrimSpace(word) == "" }) {
			return usagef("<%s> is empty", p.name)
		}
		if p.many {
			return nil
		}
		// parseSwitch also takes the older words true, false, 1 and 0.
		if p.choices != nil && p.name != "on|off" && p.name != "on|off|inherit" && !slices.Contains(p.choices, got[i]) {
			return usagef("%q is not one of %s%s", got[i], strings.Join(p.choices, ", "), didYouMean(got[i], p.choices))
		}
	}
	if len(got) > len(want) {
		if len(want) > 0 && want[len(want)-1].name == "header" { // the word can be the key, so the error does not repeat it
			return usagef("there is a word too much. The key does not belong into the command: --value-stdin asks for it")
		}
		return usagef("unexpected argument %q", got[len(want)])
	}
	return nil
}

func didYouMean(word string, names []string) string {
	if near := closest(word, names); near != "" {
		return fmt.Sprintf(". Did you mean %q?", near)
	}
	return ""
}

// closest returns the name that word was probably meant to be, or "" when none is near.
func closest(word string, names []string) string {
	word = strings.ToLower(word)
	best, bestEdits := "", min(2, len(word)/2)+1
	for _, name := range names {
		edits := editDistance(word, strings.ToLower(name))
		if len(word) > 1 && strings.HasPrefix(name, word) {
			edits = 0
		}
		if edits < bestEdits {
			best, bestEdits = name, edits
		}
	}
	return best
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			edit := diagonal
			if a[i] != b[j] {
				edit++
			}
			diagonal = row[j+1]
			row[j+1] = min(edit, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}
