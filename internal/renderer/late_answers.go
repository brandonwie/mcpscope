package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// When the user says that Codex may always use a tool, Codex saves that in the file that had the server when it
// started. The server can have left the file by then. Codex does not start in a folder whose file says something
// about a server and not how to reach it, unless its own settings know the server.

// CodexHalves returns the tables in the Codex config of a folder that stop Codex there for that reason.
func CodexHalves(dir string, opts Options) (tables []string) {
	text, _ := readFile(ConfigFile(dir, "codex"))
	doc, err := parseCodex(string(text))
	if err != nil {
		return nil
	}
	names := opts.halves(doc)
	for _, p := range doc.parts {
		if _, code, _ := statement(p.raw); slices.Contains(names, p.id) && strings.HasPrefix(code, "[") {
			tables = append(tables, code)
		}
	}
	return tables
}

// halves returns the servers that neither a config nor Codex's own settings say how to reach. What MCPScope cannot
// read is no such server.
func (o Options) halves(d tomlDoc) (names []string) {
	for name, text := range d.entries() {
		if table, err := CodexServerTables(text); err == nil && codexForm(table[name]) == "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	own, err := codexServers(o.forAllWork("codex"))
	return slices.DeleteFunc(names, func(name string) bool { return err != nil || codexForm(own[name]) != "" })
}

// lateAnswers returns the servers of MCPScope of which a config has nothing but an answer that stops Codex. rec is
// what MCPScope remembers of the file.
func (r *reconciler) lateAnswers(d tomlDoc, rec receipt) map[string]bool {
	late, halves := map[string]bool{}, r.halves(d)
	for _, name := range d.onlyAnswers() {
		_, wrote := rec.Servers[name]
		_, listed := r.m.Servers[name]
		own := wrote || listed || d.owned[name] || slices.Contains(rec.Had, name) || name == manifest.GatewayServerName
		if own && slices.Contains(halves, name) {
			late[name] = true
		}
	}
	return late
}

func lateNote(late map[string]bool) string {
	if len(late) == 0 {
		return ""
	}
	return loses + "what Codex saved about " + inWords(sortedKeys(late)) + " after that had left, because Codex does not start with it"
}

// dropLateAnswers takes them out in a repository that has no Codex now. It leaves a file alone that Git shares, or
// that is not only for this folder, and then the health check says what stops Codex.
func (r *reconciler) dropLateAnswers(dir string) error {
	rel := agentFiles["codex"][0]
	path := filepath.Join(dir, rel)
	first := true
	return Again(func() error {
		if !first || r.gitChanged(dir) {
			r.settleRetry(dir)
		}
		first = false
		if r.lock != "" {
			return nil
		}
		old, _ := readFile(path)
		doc, err := parseCodex(string(old))
		if err != nil {
			return nil
		}
		late := r.lateAnswers(doc, receipt{})
		if len(late) == 0 {
			return nil
		}
		fi, err := os.Lstat(path)
		if link, _ := above(dir, rel); err != nil || link || !fi.Mode().IsRegular() || SameFolder(path, r.forAllWork("codex")) {
			return nil
		}
		git := r.askGit(dir)
		git.open.Wait()
		if git.sharedErr != nil || git.shares("codex") {
			return nil
		}
		var next []byte
		if text := doc.without(late); strings.TrimSpace(strings.TrimPrefix(text, scanner.ByteOrderMark)) != "" {
			next = []byte(text)
		}
		out := *r
		out.clean = true // nothing of MCPScope is in the file after that
		err = out.apply("codex", path, path, old, next, receipt{Mode: uint32(fi.Mode().Perm())}, false, lateNote(late))
		if err == nil && next == nil && !r.DryRun && !r.CheckOnly {
			err = removeEmpty(filepath.Dir(path))
		}
		return err
	})
}
