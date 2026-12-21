package team

import (
	"regexp"
	"strconv"
	"strings"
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
}

var (
	commitRE = regexp.MustCompile(`(?i)\b[0-9a-f]{40}\b|\b[0-9a-f]{64}\b`)
	shortRE  = regexp.MustCompile(`(?i)\b[0-9a-f]{7,39}\b`)
	roundRE  = regexp.MustCompile(`第\s*(\d{1,3})\s*轮|(?i)\bround\s*[:：#]?\s*(\d{1,3})\b|\br(\d{1,3})\b`)
	prRE     = regexp.MustCompile(`(?i)\bPR\s*#?\s*(\d{1,7})\b`)
	fieldRE  = regexp.MustCompile(`^\s*(?:[-*]\s*)?(?:\*\*)?([^:：|*]{1,24}?)(?:\*\*)?\s*[:：]\s*(.+?)\s*$`)
	tableRE  = regexp.MustCompile(`^\s*\|\s*([^|]{1,24}?)\s*\|\s*(.+?)\s*\|`)
)

// key words per field, matched against a line's label in lower case.
var noteKeys = map[string][]string{
	"source":  {"pr", "工作项", "来源", "需求", "任务编号", "work item"},
	"version": {"head sha", "head", "送验版本", "提交", "提交号", "commit", "版本", "sha"},
	"basis":   {"验收依据", "产品依据", "依据", "设计稿", "任务书", "basis"},
	"round":   {"轮次", "送验轮次", "round"},
	"deliver": {"交付物", "产物", "deliverables"},
}

func keyOf(label string) string {
	label = strings.ToLower(strings.TrimSpace(label))
	for _, k := range []string{"version", "basis", "round", "deliver", "source"} {
		for _, w := range noteKeys[k] {
			if label == w || strings.HasPrefix(label, w) {
				return k
			}
		}
	}
	return ""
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
func ParseNote(text string) Note {
	var n Note
	inDeliver := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#") {
			h := strings.TrimSpace(strings.TrimLeft(trim, "#"))
			inDeliver = keyOf(h) == "deliver"
			if n.Title == "" && strings.HasPrefix(trim, "# ") {
				n.Title = clip(h, 64)
			}
			continue
		}
		if inDeliver {
			if item := strings.TrimSpace(strings.TrimLeft(trim, "-*0123456789.、 ")); item != "" && (strings.HasPrefix(trim, "-") || strings.HasPrefix(trim, "*") || (len(trim) > 1 && trim[0] >= '0' && trim[0] <= '9')) {
				if len(n.Deliverables) < 20 {
					n.Deliverables = append(n.Deliverables, clip(item, 200))
				}
				continue
			}
			if trim != "" {
				inDeliver = false
			}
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
			if len(n.Deliverables) == 0 {
				for _, item := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' }) {
					if item = clip(item, 200); item != "" && len(n.Deliverables) < 20 {
						n.Deliverables = append(n.Deliverables, item)
					}
				}
			}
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
	if n.Deliverables == nil {
		n.Deliverables = []string{}
	}
	if n.Missing == nil {
		n.Missing = []string{}
	}
	return n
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
