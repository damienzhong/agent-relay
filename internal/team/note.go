package team

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Note is what a handoff note (送验单) offers for a new acceptance task.
// It is read with plain rules, never a model; the owner confirms or fills
// every field on the preview before anything is created.
type Note struct {
	Title        string   `json:"title"`
	Source       string   `json:"source"`  // the stable work item, e.g. "PR #1329"
	Version      string   `json:"version"` // a full commit as written
	Basis        string   `json:"basis"`   // the acceptance basis and its version
	Round        int      `json:"round"`
	Deliverables []string `json:"deliverables"`
	Missing      []string `json:"missing"` // fields the note did not say
	// Warnings are what the reading changed: a deliverable cut to
	// maxItem characters, items past maxItems left out.
	Warnings []string `json:"warnings"`
}

// The limits of the deliverables, as Create checks them.
const (
	maxItems = 20
	maxItem  = 200
)

var (
	commitRE = regexp.MustCompile(`(?i)\b[0-9a-f]{40}\b|\b[0-9a-f]{64}\b`)
	shortRE  = regexp.MustCompile(`(?i)\b[0-9a-f]{7,39}\b`)
	roundRE  = regexp.MustCompile(`第\s*(\d{1,3})\s*轮|(?i)\bround\s*[:：#]?\s*(\d{1,3})\b|\br(\d{1,3})\b`)
	prRE     = regexp.MustCompile(`(?i)\bPR\s*#?\s*(\d{1,7})\b`)
	fieldRE  = regexp.MustCompile(`^\s*(?:[-*]\s*)?(?:\*\*)?([^:：|*]{1,24}?)(?:\*\*)?\s*[:：]\s*(.+?)\s*$`)
	// labelRE is a field label with nothing after it ("交付物："): its
	// values are the list below.
	labelRE = regexp.MustCompile(`^\s*(?:[-*]\s*)?(?:\*\*)?([^:：|*]{1,24}?)(?:\*\*)?\s*[:：]\s*$`)
	// itemRE is a list item: "- x", "* x", "+ x", "• x", "1. x", "1、x", "1) x",
	// indented with spaces, tabs or full-width spaces.
	itemRE  = regexp.MustCompile(`^[\s\x{3000}]*(?:[-*+•][\s\x{3000}]+|\d{1,3}(?:[.、)）][\s\x{3000}]*|[\s\x{3000}]+))(.*?)[\s\x{3000}]*$`)
	tableRE = regexp.MustCompile(`^\s*\|\s*([^|]{1,24}?)\s*\|\s*(.+?)\s*\|`)
)

// key words per field, matched against a line's label in lower case.
var noteKeys = map[string][]string{
	"source":  {"pr", "工作项", "来源", "需求", "任务编号", "work item"},
	"version": {"head sha", "head", "送验版本", "提交", "提交号", "commit", "版本", "sha"},
	"basis":   {"验收依据", "产品依据", "依据", "设计稿", "任务书", "basis"},
	"round":   {"轮次", "送验轮次", "round"},
	"deliver": {"交付物", "产物", "deliverables"},
}

// keyOf is the field a line's label names. 交付物 must be the whole label
// (a line of prose such as 「交付物的写法：…」 is not a deliverable); the
// other fields may have words after their key (「送验版本号」).
func keyOf(label string) string {
	label = strings.ToLower(strings.TrimSpace(label))
	for _, k := range []string{"version", "basis", "round", "deliver", "source"} {
		for _, w := range noteKeys[k] {
			if label == w || (k != "deliver" && strings.HasPrefix(label, w)) {
				return k
			}
		}
	}
	return ""
}

// addItem adds one deliverable as written: never split at the commas or
// semicolons inside it, no characters removed. One longer than maxItem
// is cut and marked; past maxItems the rest are left out. Both are told
// in Warnings.
func (n *Note) addItem(item string) {
	item = strings.TrimSpace(item)
	if item == "" {
		return
	}
	if len(n.Deliverables) == maxItems {
		n.Warnings = append(n.Warnings, fmt.Sprintf("交付物超过 %d 项，只取了前 %d 项，其余请核对后补上。", maxItems, maxItems))
	}
	if len(n.Deliverables) >= maxItems {
		n.Deliverables = append(n.Deliverables, item) // trimmed below
		return
	}
	n.Deliverables = append(n.Deliverables, n.cut(len(n.Deliverables), item))
}

// joinItem puts a sub-item (a list item indented below the previous one)
// at the end of the last deliverable, after 「；」: last is that
// deliverable as written so far, before any cut. The result is cut and
// marked like any other.
func (n *Note) joinItem(last, sub string) string {
	sub = strings.TrimSpace(sub)
	if sub == "" || len(n.Deliverables) == 0 {
		return last
	}
	return n.setLast(last + "；" + sub)
}

// continueItem puts a continued line (text under an item that is not an
// item itself) at the end of the last deliverable: after a space between
// two Latin letters or digits, else directly. A line that is not indented
// is a guess (Markdown's lazy continuation): it is told in Warnings.
func (n *Note) continueItem(last, line string, guess bool) string {
	line = strings.TrimSpace(line)
	if line == "" || len(n.Deliverables) == 0 {
		return last
	}
	sep := ""
	a, _ := utf8.DecodeLastRuneInString(last)
	b, _ := utf8.DecodeRuneInString(line)
	if a < utf8.RuneSelf && b < utf8.RuneSelf && (unicode.IsLetter(a) || unicode.IsDigit(a)) && (unicode.IsLetter(b) || unicode.IsDigit(b)) {
		sep = " "
	}
	if guess {
		w := fmt.Sprintf("第 %d 项交付物下面有一行没有缩进的文字，已当作这一项的续行接在后面，请核对。", len(n.Deliverables))
		if !slices.Contains(n.Warnings, w) {
			n.Warnings = append(n.Warnings, w)
		}
	}
	return n.setLast(last + sep + line)
}

// setLast replaces the last deliverable with item (as written), cut and
// marked like any other; it returns item.
func (n *Note) setLast(item string) string {
	i := len(n.Deliverables) - 1
	if i >= maxItems {
		n.Deliverables[i] = item // trimmed in ParseNote
	} else {
		n.Deliverables[i] = n.cut(i, item)
	}
	return item
}

// cut is item i (from 0) as kept: one longer than maxItem is cut to
// maxItem characters ending in 「…」, told once in Warnings.
func (n *Note) cut(i int, item string) string {
	r := []rune(item)
	if len(r) <= maxItem {
		return item
	}
	w := fmt.Sprintf("第 %d 项交付物超过 %d 字，截到了 %d 字（末尾是「…」），请核对。", i+1, maxItem, maxItem)
	if !slices.Contains(n.Warnings, w) {
		n.Warnings = append(n.Warnings, w)
	}
	return string(r[:maxItem-1]) + "…"
}

// indentOf is how far a line is indented: a tab counts as 4 spaces.
func indentOf(line string) int {
	w := 0
	for _, c := range line {
		switch c {
		case ' ', '\u3000':
			w++ // a full-width space counts as one
		case '\t':
			w += 4
		default:
			return w
		}
	}
	return w
}

func clip(s string, n int) string {
	s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "`*"))
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ParseNote reads the fields a note states. Only the first value of each
// field counts, so a later quote of another version does not replace it.
// Deliverables are every item: each line that starts with 「交付物：」, and
// the list (1. / - / *) under a 「交付物：」 line with nothing after it or
// under a 交付物 heading.
//
// In the list, an item indented more than the list's items (a sub-item) is
// not one of its own: it is joined to the item above with 「；」.
func ParseNote(text string) Note {
	var n Note
	inDeliver := false
	// The list being read: how far its items are indented (-1 before the
	// first) and its last item as written, for the sub-items below it.
	base, last := -1, ""
	blank := false // the line before was empty
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		after := blank
		blank = trim == ""
		if strings.HasPrefix(trim, "#") {
			h := strings.TrimSpace(strings.TrimLeft(trim, "#"))
			inDeliver = keyOf(h) == "deliver"
			base, last = -1, ""
			if n.Title == "" && strings.HasPrefix(trim, "# ") {
				n.Title = clip(h, 64)
			}
			continue
		}
		if inDeliver {
			if trim == "" {
				continue
			}
			if m := itemRE.FindStringSubmatch(line); m != nil {
				if in := indentOf(line); base >= 0 && in > base && last != "" {
					last = n.joinItem(last, m[1])
				} else if item := strings.TrimSpace(m[1]); item != "" {
					base, last = in, item
					n.addItem(item)
				}
				continue
			}
			// Text under an item: indented, it continues the item; right
			// below it without indent (and not a field), it is taken as a
			// continuation too, and told.
			if base >= 0 && last != "" && !field(line) {
				if indentOf(line) > base {
					last = n.continueItem(last, line, false)
					continue
				}
				if !after {
					last = n.continueItem(last, line, true)
					continue
				}
			}
			inDeliver = false
		}
		if m := labelRE.FindStringSubmatch(line); m != nil {
			inDeliver = keyOf(m[1]) == "deliver"
			base, last = -1, ""
			continue
		}
		m := fieldRE.FindStringSubmatch(line)
		if m == nil {
			m = tableRE.FindStringSubmatch(line)
		}
		if m == nil {
			continue
		}
		value := strings.TrimSpace(m[2])
		switch keyOf(m[1]) {
		case "version":
			if n.Version == "" {
				if c := commitRE.FindString(value); c != "" {
					n.Version = strings.ToLower(c)
				} else if c := shortRE.FindString(value); c != "" {
					n.Version = strings.ToLower(c)
				}
			}
		case "basis":
			if n.Basis == "" {
				n.Basis = clip(value, 200)
			}
		case "round":
			if n.Round == 0 {
				if v, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && v > 0 && v < 1000 {
					n.Round = v
				} else {
					n.Round = roundOf(value)
				}
			}
		case "deliver":
			n.addItem(value)
		case "source":
			if n.Source == "" {
				if pr := prRE.FindStringSubmatch(m[1] + " " + value); pr != nil {
					n.Source = "PR #" + pr[1]
				} else {
					n.Source = clip(value, 120)
				}
			}
		}
	}
	if n.Source == "" {
		if pr := prRE.FindStringSubmatch(text); pr != nil {
			n.Source = "PR #" + pr[1]
		}
	}
	if n.Round == 0 {
		n.Round = roundOf(text)
	}
	for _, f := range []struct {
		name string
		ok   bool
	}{{"工作项来源", n.Source != ""}, {"送验版本", len(n.Version) == 40 || len(n.Version) == 64}, {"验收依据", n.Basis != ""}, {"轮次", n.Round > 0}, {"交付物", len(n.Deliverables) > 0}} {
		if !f.ok {
			n.Missing = append(n.Missing, f.name)
		}
	}
	if len(n.Deliverables) > maxItems {
		n.Deliverables = n.Deliverables[:maxItems]
	}
	if n.Deliverables == nil {
		n.Deliverables = []string{}
	}
	if n.Warnings == nil {
		n.Warnings = []string{}
	}
	if n.Missing == nil {
		n.Missing = []string{}
	}
	return n
}

// field reports whether line is a field of the note (「轮次：2」, 「交付物：」)
// rather than text.
func field(line string) bool {
	if labelRE.MatchString(line) {
		return true
	}
	m := fieldRE.FindStringSubmatch(line)
	return m != nil && keyOf(m[1]) != ""
}

func roundOf(s string) int {
	m := roundRE.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	for _, g := range m[1:] {
		if v, err := strconv.Atoi(g); err == nil && v > 0 {
			return v
		}
	}
	return 0
}
