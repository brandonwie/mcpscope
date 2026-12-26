package daemon

import (
	"fmt"
	"maps"
	"os"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// gitLook is a look at the files that decide what Git sees in a folder, see renderer.GitFiles. It opens none of them
// and starts no Git process, so the service can look all the time.
type gitLook struct {
	files []string
	at    time.Time // the start of the look
	state string    // changes with each of the files
}

func lookAtGit(files []string) gitLook {
	look := gitLook{files: files, at: time.Now()}
	for _, file := range files {
		if fi, err := os.Stat(file); err == nil {
			look.state += fmt.Sprint(fi.ModTime().UnixNano(), fi.Size())
		}
		look.state += " "
	}
	return look
}

// lookForRules is the part about Git of a look at the folder of a repository.
func (d *Daemon) lookForRules(f *repoFolder) {
	d.folderMu.Lock()
	looks := maps.Clone(f.git)
	d.folderMu.Unlock()
	for folder, last := range looks {
		if _, err := os.Stat(folder); err == nil { // In a folder that went away Git sees nothing.
			looks[folder] = lookAtGit(last.files)
		}
	}
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	for folder, look := range looks {
		if last, there := f.git[folder]; there && last.at.Before(look.at) { // Else a pass knows better by now.
			f.git[folder] = look
		}
	}
}

// gitLooks returns what the last look at the folder of a repository found.
func (d *Daemon) gitLooks(path string) map[string]gitLook {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	if f := d.folders[path]; f != nil {
		return maps.Clone(f.git)
	}
	return nil
}

// keepLooks hands over what a pass found out about Git. The next looks at the folder compare with it.
func (d *Daemon) keepLooks(path string, git map[string]gitLook) {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	d.folders[path].git = maps.Clone(git)
}

// lookAgain starts a pass over the folders in which Git can see other files than after their last one. A rule in
// .gitignore can show the access token at any time, and anybody can add a config file to Git. Git changes its index
// all day, so there is a pause between two of these passes.
func (s *repoSync) lookAgain(now map[string]gitLook, settings *manifest.Manifest, pause time.Duration) {
	if s.pass != nil || time.Now().Before(s.again) {
		return
	}
	changed := false
	for folder, look := range now {
		if last, seen := s.git[folder]; seen && last.state != look.state {
			changed, s.git[folder] = true, look
			delete(s.right, folder)
		}
	}
	if changed {
		s.tries, s.again = 0, time.Now().Add(pause)
		s.begin(settings, s.right)
		s.pass.repair = true
	}
}
