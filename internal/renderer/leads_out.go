package renderer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// LeadsOut returns where the exclude file of a repository really is when it, or the folder info, is a link that leads
// out of the Git folder, and "" else. MCPScope does not write there. That file can be any file of the person, because
// a folder that came with a download can have such a link.
func LeadsOut(exclude string) string {
	info := filepath.Dir(exclude)
	git := realFile(filepath.Dir(info))
	for _, path := range []string{info, exclude} {
		if _, err := os.Readlink(path); err != nil {
			continue
		}
		real, ok := resolveLink(path)
		if below, err := filepath.Rel(git, real); !ok || err != nil || below == ".." || strings.HasPrefix(below, "../") {
			if path == info {
				real = filepath.Join(real, filepath.Base(exclude))
			}
			return real
		}
	}
	return ""
}

// resolveLink resolves a path whose target (or part of it) may not exist yet, following up to 40 links.
// It returns ok=false when the links form a loop.
func resolveLink(path string) (string, bool) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real, true
	}
	cur := path
	for range 40 {
		if target, err := os.Readlink(cur); err == nil {
			if filepath.IsAbs(target) {
				cur = filepath.Clean(target)
			} else {
				cur = filepath.Join(filepath.Dir(cur), target)
			}
			if real, err := filepath.EvalSymlinks(cur); err == nil {
				return real, true
			}
			continue
		}
		var tail []string
		for base := cur; ; base = filepath.Dir(base) {
			if real, err := filepath.EvalSymlinks(base); err == nil {
				joined := filepath.Join(append([]string{real}, tail...)...)
				if joined == cur {
					return joined, true
				}
				cur = joined
				break
			}
			if target, err := os.Readlink(base); err == nil {
				if filepath.IsAbs(target) {
					base = filepath.Clean(target)
				} else {
					base = filepath.Join(filepath.Dir(base), target)
				}
				cur = filepath.Join(append([]string{base}, tail...)...)
				break
			}
			parent := filepath.Dir(base)
			if parent == base {
				return cur, true
			}
			tail = append([]string{filepath.Base(base)}, tail...)
		}
	}
	return cur, false
}

func outsideReason(exclude, real string) string {
	return fmt.Sprintf("%s leads out of the Git folder to %s", Tilde(exclude), Tilde(real))
}

// UnhiddenByGit returns the exclude lines for those of agents whose config file Git would see when the exclude file
// leads out of the Git folder. It returns nil otherwise.
func UnhiddenByGit(dir string, agents []string) []string {
	exclude, _, err := ExcludeFile(dir, "claude")
	if err != nil || LeadsOut(exclude) == "" {
		return nil
	}
	why, _, err := seenByGit(dir)
	if err != nil {
		return nil
	}
	var lines []string
	for _, v := range agents {
		if why[v] != "" {
			if _, line, err := ExcludeFile(dir, v); err == nil {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// nameLines says once for a repository which lines a person has to add, because MCPScope does not: see LeadsOut.
func (r *reconciler) nameLines() {
	exclude, _, err := ExcludeFile(r.root, "claude")
	outside := LeadsOut(exclude)
	if err != nil || outside == "" {
		return
	}
	why := outsideReason(exclude, outside)
	first, lines := -1, []string{TempLine}
	for i, a := range r.report.Actions {
		if a.Repo != r.slug || !a.refused() || !strings.Contains(a.Detail, why) {
			continue
		}
		if first < 0 {
			first = i
		}
		if _, line, err := ExcludeFile(r.root, a.Vendor); err == nil && !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if first >= 0 {
		r.report.Actions[first].Detail += ". MCPScope does not change that file. Add these lines to it or to .gitignore yourself, and try again: " + inWords(lines)
	}
}
