package card

import (
	"regexp"
	"strings"

	"agentrelay/internal/card/lark"
)

// Lark replies are cleaned the way kiro-bridge's format_md does before they
// are drawn (R3, 对齐 kiro-bridge): 「」 quotes are dropped, headings of one to
// three # become ####, and from the fifth table on, a table is shown as code.
var (
	headingLine = regexp.MustCompile(`^#{1,3} +`)
	quoteMarks  = strings.NewReplacer("「", "", "」", "")
)

// maxPlainTables is how many tables a reply shows as tables; the rest are code.
const maxPlainTables = 4

// larkReply is the Lark form of a reply's markdown.
func larkReply(s string) string {
	return lark.Markdown(cleanMarkdown(s))
}

// cleanMarkdown applies the kiro-bridge rules outside code blocks.
func cleanMarkdown(s string) string {
	lines := strings.Split(quoteMarks.Replace(s), "\n")
	out := make([]string, 0, len(lines))
	fence := ""
	tables := 0
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if fence != "" {
			out = append(out, l)
			if lark.ClosesFence(l, fence) {
				fence = ""
			}
			continue
		}
		if f := lark.OpensFence(l); f != "" {
			fence = f
			out = append(out, l)
			continue
		}
		if i+1 < len(lines) && isTableRow(l) && isTableSeparator(lines[i+1]) {
			end := i + 2
			for end < len(lines) && isTableRow(lines[end]) {
				end++
			}
			tables++
			if tables > maxPlainTables {
				out = append(out, "```")
				out = append(out, lines[i:end]...)
				out = append(out, "```")
			} else {
				out = append(out, lines[i:end]...)
			}
			i = end - 1
			continue
		}
		out = append(out, headingLine.ReplaceAllString(l, "#### "))
	}
	return strings.Join(out, "\n")
}

// isTableRow tells a markdown table row: a line that starts with a pipe.
func isTableRow(l string) bool {
	return strings.HasPrefix(strings.TrimSpace(l), "|")
}

// isTableSeparator tells the 「| --- |」 line under a table's header.
func isTableSeparator(l string) bool {
	t := strings.TrimSpace(l)
	return strings.HasPrefix(t, "|") && strings.Contains(t, "-") && strings.Trim(t, "|-: ") == ""
}
