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
		target, err := os.Readlink(path)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil { // it leads nowhere at the moment
			if real = target; !filepath.IsAbs(real) {
				real = filepath.Join(realFile(filepath.Dir(path)), real)
			}
		}
		if below, err := filepath.Rel(git, real); err != nil || below == ".." || strings.HasPrefix(below, "../") {
			if path == info {
				real = filepath.Join(real, filepath.Base(exclude))
			}
			return real
		}
	}
	return ""
}

func outsideReason(exclude, real string) string {
	return fmt.Sprintf("%s leads out of the Git folder to %s", Tilde(exclude), Tilde(real))
}

// nameLines says once for a repository which lines a person has to add, because MCPScope does not: see LeadsOut.
func (r *reconciler) nameLines() {
	exclude, _, err := ExcludeFile(r.root, "claude")
	outside := LeadsOut(exclude)
	if err != nil || outside == "" {
		return
	}
	why := outsideReason(exclude, outside)
	i := slices.IndexFunc(r.report.Actions, func(a Action) bool { return a.Repo == r.slug && a.refused() && strings.Contains(a.Detail, why) })
	if i < 0 {
		return
	}
	lines := []string{TempLine}
	for _, v := range r.repo.Vendors {
		if _, line, err := ExcludeFile(r.root, v); err == nil {
			lines = append(lines, line)
		}
	}
	r.report.Actions[i].Detail += ". MCPScope does not change that file. Add these lines to it or to .gitignore yourself, and try again: " + inWords(lines)
}
