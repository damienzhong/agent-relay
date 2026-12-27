package team

import "testing"

// A design report's screen table may carry more columns than the number, the
// name and the file (the source of each screen, a link): they are not part
// of the name.
func TestScreenLineIgnoresLinkColumns(t *testing.T) {
	for _, c := range []struct{ line, n, name, file string }{
		{"| 01 | 投资首页浅色，今日盈亏与分时走势 | `01-overview-light.png` | [xsbSr](/Users/owner/project/app/prototypes/V6.pen:409) |", "01", "投资首页浅色，今日盈亏与分时走势", "01-overview-light.png"},
		{"| 01 | 成员页入口 | 01-members.png |", "01", "成员页入口", "01-members.png"},
		{"- 02-invite.png 邀请权限", "", "邀请权限", "02-invite.png"},
	} {
		s, ok := screenLine(c.line)
		if !ok || s.N != c.n || s.Name != c.name || s.File != c.file {
			t.Errorf("%q: %+v %v", c.line, s, ok)
		}
	}
}
