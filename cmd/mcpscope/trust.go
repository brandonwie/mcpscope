package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/t3code"
)

// trustReport is what `trust --json` prints.
type trustReport struct {
	Repo       string `json:"repo"`
	CodexTrust string `json:"codex_trust"` // trusted, not_trusted, refused or unknown
	BackupID   string `json:"backup_id"`   // "" when nothing changed
}

func setupTrust(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	repo := fs.String("repo", "", "the `repo`, by name or path; the same as the argument")
	yes := fs.Bool("yes", false, "do not ask")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		ref, err := oneOf(args, "repo", *repo)
		if err != nil {
			return err
		}
		m, err := loadManifest(*path)
		if err != nil {
			return err
		}
		slug, dir, err := codexFolder(m, ref)
		if err != nil {
			return err
		}
		r := trustReport{Repo: slug}
		var folder string
		if r.CodexTrust, folder, err = migrate.PlanTrust(dir); err != nil {
			return err
		}
		if why := codexStops(audit.LoadCodexTrust(), m, slug, dir); why != "" {
			return errors.New(why)
		}
		if r.CodexTrust == audit.NotTrusted || r.CodexTrust == audit.Refused {
			agreed, err := r.explain(folder, *yes)
			if agreed && err == nil {
				r.BackupID, err = r.trust(*path, dir, folder)
				r.CodexTrust = audit.Trusted
			}
			if err != nil {
				return err
			}
		}
		if *asJSON {
			return printJSON(r)
		}
		r.print(folder)
		return nil
	}
}

// codexFolder returns the repository that ref names, with its folder. A path in a linked worktree means
// the worktree, because Codex can have an answer of its own for it.
func codexFolder(m *manifest.Manifest, ref string) (slug, dir string, err error) {
	if slug, err = findRepo(m, ref); err != nil {
		return "", "", err
	}
	if err := noAgents(m, slug); err != nil {
		return "", "", err
	}
	repo := m.Repos[slug]
	if !slices.Contains(repo.Vendors, "codex") {
		agents := slices.Sorted(slices.Values(append([]string{"codex"}, repo.Vendors...)))
		return "", "", fmt.Errorf("Codex gets no servers from MCPScope in %s. To change that: mcpscope agents %s --repo %s", slug, strings.Join(agents, " "), slug)
	}
	if ref == slug {
		ref = repo.Path
	} else if ref == "" {
		ref = "."
	}
	if dir, err = repoFolder(ref); err != nil {
		return "", "", err
	}
	at, err := locate(dir)
	return slug, at.Top, err
}

// explain says what the trust means, and asks for a yes unless the command line has it.
func (r trustReport) explain(folder string, yes bool) (agreed bool, err error) {
	warn("This lets Codex trust %s. Codex then uses all settings in the .codex folder of this repository, not only the ones of MCPScope.\n", tilde(folder))
	if r.CodexTrust == audit.Refused {
		warn("You told Codex before not to trust it.\n")
	}
	if yes {
		return true, nil
	}
	answer, err := ask("Go on? (y/N) ", true)
	if errors.Is(err, errNoTerminal) {
		err = fmt.Errorf("there is no terminal to ask you, so nothing changed. Say yes with: mcpscope trust %s --yes", r.Repo)
	}
	return slices.Contains([]string{"y", "yes"}, strings.ToLower(strings.TrimSpace(answer))), err
}

// trust does what the person agreed to. Codex can get another answer while the question is open, and also one
// for the folder of a worktree.
func (r trustReport) trust(path, dir, folder string) (backupID string, err error) {
	state, now, err := migrate.PlanTrust(dir)
	if err != nil {
		return "", err
	}
	if state != audit.Trusted && (state != r.CodexTrust || now != folder) {
		return "", errors.New("the settings of Codex changed while the question was open, so nothing changed here. Run the command again")
	}
	return migrate.TrustCodex(manifest.DefaultStateDir(), path, r.Repo, dir)
}

func (r trustReport) print(folder string) {
	switch {
	case r.BackupID != "":
		say("Codex trusts %s now, and uses its settings from the next chat on.%s\nUndo with: mcpscope restore %s\n", tilde(folder), inT3Code("them"), r.BackupID)
	case r.CodexTrust == audit.Trusted:
		say("Codex uses the settings of %s already, so nothing changed.\n", r.Repo)
	case r.CodexTrust == audit.Unknown:
		say("Codex has no settings on this computer yet, so nothing changed. It asks whether it can trust %s when you start it there in a terminal.\n", tilde(folder))
	default:
		say("Nothing changed.\n")
	}
}

// noTrust says why Codex does not use the servers of a repository. Any other answer of audit.CodexTrust.Of
// is no reason to say something.
var noTrust = map[string]string{
	audit.NotTrusted: " yet, because it does not trust the folder",
	audit.Refused:    ", because you told it not to trust the folder",
}

func sayTrust(slug, state string) {
	if why := noTrust[state]; why != "" {
		say("Codex does not use the servers of %s%s. To change that: mcpscope trust %s\n", slug, why, slug)
	}
}

// inT3Code adds when a chat in T3 Code has something that Codex reads only at the start of a chat: T3 Code
// starts a chat again that rested. Without T3 Code nobody reads about it.
func inT3Code(what string) string {
	if t3code.Home() == "" {
		return ""
	}
	return " In T3 Code, a chat that rested for a few minutes has " + what + " too."
}
