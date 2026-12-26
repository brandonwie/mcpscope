package gitrepo

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Package is what npm publish would send to everybody.
type Package struct {
	Name  string
	Files []string // those of the asked files that would be in it
	Rules string   // the file that decides about them: package.json, .npmignore or .gitignore
}

// PackageWith returns the package of a folder when some files would be in it, else nil. npm, pnpm, Yarn and Bun do not
// read .git/info/exclude. These are the documented rules of npm: it never publishes a package that is private, or that has
// no name or no version. With a list of files in package.json, only that list counts. Without one, .npmignore counts, and
// .gitignore only where there is no .npmignore. A folder below can hide its own files in both cases.
func PackageWith(dir string, files ...string) *Package {
	var about struct {
		Name, Version string
		Private       any
		Files         []string
	}
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(raw, &about) != nil || about.Name == "" || about.Version == "" || about.Private != nil && about.Private != false {
		return nil
	}
	place, err := Locate(dir)
	if err != nil {
		return nil
	}
	// Git compares the files with the rules, as if the folder had no others.
	compare := func(folder string, files []string, rules ...string) []string {
		args := append([]string{"--git-dir=" + gitDir(place.Top), "--work-tree=.", "ls-files", "-z", "--others"}, rules...)
		args = append(args, "--")
		for _, file := range files {
			args = append(args, ":(literal)"+file)
		}
		found, _ := ask(folder, args...)
		return found
	}
	p := &Package{Name: about.Name, Rules: npmRules(dir)}
	if about.Files != nil {
		p.Rules = "package.json"
		list := []string{"--ignored"} // the list has the form of an ignore file, but it says what is in
		for _, entry := range about.Files {
			entry, not := strings.CutPrefix(entry, "!")
			if entry = "/" + strings.Trim(strings.TrimPrefix(entry, "./"), "/"); not {
				entry = "!" + entry
			}
			list = append(list, "--exclude="+entry)
		}
		files = compare(dir, files, list...)
	} else if p.Rules != "" {
		files = compare(dir, files, "--exclude-from="+p.Rules)
	} else {
		p.Rules = ".gitignore"
	}
	p.Files = slices.DeleteFunc(slices.Clone(files), func(file string) bool {
		for below := path.Dir(file); below != "."; below = path.Dir(below) {
			folder := filepath.Join(dir, filepath.FromSlash(below))
			if rules := npmRules(folder); rules != "" && len(compare(folder, []string{strings.TrimPrefix(file, below+"/")}, "--exclude-from="+rules)) == 0 {
				return true
			}
		}
		return false
	})
	if len(p.Files) == 0 {
		return nil
	}
	return p
}

// npmRules returns the name of the file that hides files of a folder from npm, or "".
func npmRules(folder string) string {
	for _, name := range []string{".npmignore", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(folder, name)); err == nil {
			return name
		}
	}
	return ""
}
