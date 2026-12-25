package renderer

import "strings"

// CodexMarks takes the comments out of a Codex config by which MCPScope and B3 know their own tables
// again. It returns them and the rest of the text. A line inside a value that looks like one stays there.
func CodexMarks(src string) (marks, rest string) {
	for src != "" {
		raw, code, err := statement(src)
		if err != nil {
			return marks, rest + src
		}
		src = src[len(raw):]
		if line := strings.TrimSpace(raw); code == "" && isMark(line) {
			marks += line + "\n"
		} else {
			rest += raw
		}
	}
	return marks, rest
}

func isMark(line string) bool {
	return line == codexGeneratedNote || strings.HasPrefix(line, strings.TrimSpace(codexOwnedMarkerPrefix)) || isB3Mark(line)
}

func isB3Mark(line string) bool {
	return strings.HasPrefix(line, "# b3-managed-mcp-ids-v1:") || strings.HasPrefix(line, "# b3-generated")
}
