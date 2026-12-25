package stdio

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
)

var (
	variable    = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
	scriptFlag  = regexp.MustCompile(`^-[a-z]*c$`)
	shellByName = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true}
)

// FillIn puts the values of environment variables in the place of ${NAME} in the command of a local
// server and in its environment. The settings never hold a key, so they have only its name there.
//
// lookup knows the environment of the program that starts the server. A variable that is not in it is an
// error: a server that got the text as its key would only say later, in its own words, that something is
// wrong.
func FillIn(command []string, env map[string]string, lookup func(name string) (string, bool)) ([]string, map[string]string, error) {
	f := &filler{env: env, lookup: lookup, values: map[string]string{}}
	words := slices.Clone(command)
	for i, word := range words {
		if !isScript(command, i) {
			words[i] = f.fill(word)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(env)) {
		f.value(name)
	}
	if f.missing != "" {
		return nil, nil, fmt.Errorf("the environment variable %s is not set", f.missing)
	}
	return words, f.values, nil
}

type filler struct {
	env     map[string]string // of the server, as the settings have it
	lookup  func(string) (string, bool)
	values  map[string]string // of env, as far as they are known
	open    []string          // variables of env whose text is being filled in
	missing string
}

func (f *filler) fill(text string) string {
	return variable.ReplaceAllStringFunc(text, func(ref string) string { return f.value(ref[2 : len(ref)-1]) })
}

// value returns the value of a variable. The server's own one comes first, but PATH=/opt/bin:${PATH}
// means the PATH from outside.
func (f *filler) value(name string) string {
	if value, known := f.values[name]; known {
		return value
	}
	text, own := f.env[name]
	if !own || slices.Contains(f.open, name) {
		value, set := f.lookup(name)
		if !set && f.missing == "" {
			f.missing = name
		}
		return value
	}
	f.open = append(f.open, name)
	value := f.fill(text)
	f.open = f.open[:len(f.open)-1]
	f.values[name] = value
	return value
}

// Variables returns the names of the variables that a local server needs from outside.
func Variables(command []string, env map[string]string) (names []string) {
	find := func(of, text string) {
		for _, found := range variable.FindAllStringSubmatch(text, -1) {
			if _, own := env[found[1]]; !own || found[1] == of {
				names = append(names, found[1])
			}
		}
	}
	for _, word := range command {
		find("", word)
	}
	for name, text := range env {
		find(name, text)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// isScript reports whether a word is what a shell runs with -c. The shell fills it in itself, and it can
// have variables of its own.
func isScript(command []string, i int) bool {
	return i > 1 && scriptFlag.MatchString(command[i-1]) &&
		slices.ContainsFunc(command[:i-1], func(word string) bool { return shellByName[filepath.Base(word)] })
}
