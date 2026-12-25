package renderer

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/brandonwie/mcpscope/internal/toml"
)

// errTrustForm reports settings of Codex that name the folders in another way than Codex does.
var errTrustForm = errors.New("it lists the folders in a form that MCPScope does not change")

// SetCodexTrust writes how much Codex trusts a folder into the text of its global settings, or takes
// that out when level is empty. Every other byte stays. Codex does not start with a mistake in this
// file, so a text that cannot be changed safely is an error.
func SetCodexTrust(src, folder, level string) (string, error) {
	before, err := toml.Parse(src)
	if err != nil {
		return "", err
	}
	lines, header, old, err := trustLines(src, folder)
	if err != nil {
		return "", err
	}
	answer := "trust_level = " + strconv.Quote(level) + "\n"
	switch {
	case level == "" && old < 0:
		return src, nil
	case level == "":
		lines[old] = ""
		next := header + 1
		for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
			next++
		}
		if header >= 0 && (next == len(lines) || strings.HasPrefix(strings.TrimSpace(lines[next]), "[")) { // its table is empty now
			lines[header] = ""
			if header > 0 && strings.TrimSpace(lines[header-1]) == "" {
				lines[header-1] = ""
			}
		}
	case old >= 0:
		_, code, _ := statement(lines[old])
		_, value, _ := parseKeys(code)
		value = strings.TrimSpace(strings.TrimPrefix(value, "="))
		at := strings.Index(lines[old], code) + len(code) - len(value)
		lines[old] = lines[old][:at] + strconv.Quote(level) + lines[old][at+len(value):]
	case header >= 0:
		lines[header] = endLine(lines[header]) + answer
	default:
		if last := len(lines) - 1; last >= 0 {
			lines[last] = endLine(lines[last])
			if strings.TrimSpace(lines[last]) != "" {
				lines = append(lines, "\n")
			}
		}
		lines = append(lines, "[projects."+formatTomlKey(folder)+"]\n"+answer)
	}
	text := strings.Join(lines, "")
	after, err := toml.Parse(text)
	takeTrust(before, folder)
	if err != nil || takeTrust(after, folder) != level || !reflect.DeepEqual(before, after) {
		return "", errTrustForm
	}
	return text, nil
}

func endLine(line string) string { return strings.TrimSuffix(line, "\n") + "\n" }

// trustLines splits the global settings of Codex into statements. header opens the table of the folder,
// and old has its level. They are -1 when there is none.
func trustLines(src, folder string) (lines []string, header, old int, err error) {
	entry := []string{"projects", folder}
	var table []string
	header, old = -1, -1
	odd := false // the folder is there, or all of them are, but not in a table that can get a line
	for src != "" {
		raw, code, err := statement(src)
		if err != nil {
			return nil, 0, 0, errTrustForm
		}
		src, lines = src[len(raw):], append(lines, raw)
		if code == "" {
			continue
		}
		keys, _, err := parseKeys(strings.TrimLeft(code, "["))
		if err != nil {
			return nil, 0, 0, errTrustForm
		}
		opens, path := code[0] == '[', append(slices.Clone(table), keys...)
		if opens {
			path, table = keys, keys
		}
		switch about := path[:min(2, len(path))]; {
		case opens && slices.Equal(path, entry):
			odd = odd || header >= 0
			header = len(lines) - 1
		case opens:
		case slices.Equal(path, append(entry, "trust_level")):
			old = len(lines) - 1
		case slices.Equal(path, entry[:1]), slices.Equal(about, entry) && !slices.Equal(table, entry):
			odd = true
		}
	}
	if odd && old < 0 {
		return nil, 0, 0, errTrustForm
	}
	return lines, header, old, nil
}

// takeTrust takes the level of a folder out of parsed settings of Codex, and returns it.
func takeTrust(settings map[string]any, folder string) string {
	projects, _ := settings["projects"].(map[string]any)
	project, _ := projects[folder].(map[string]any)
	level, _ := project["trust_level"].(string)
	delete(project, "trust_level")
	if len(project) == 0 {
		delete(projects, folder)
	}
	if len(projects) == 0 {
		delete(settings, "projects")
	}
	return level
}
