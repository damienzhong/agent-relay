package card

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"agentrelay/internal/card/lark"
)

// OutFile is a file the AI asked to send back: a line 【图片】/<path> or
// 【文件】/<path> of its final reply (R5.14).
type OutFile struct {
	Kind string `json:"kind"` // image or file
	Path string `json:"path"` // as the AI wrote it; Files checks it
}

// Unsent is a file not sent back, listed on the task card as
// 没有发送：<Name>：<Reason>.
type Unsent struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// maxPages is the most pages one reply is sent as; the rest is left on the
// computer and the task card says how many pages were not sent.
const maxPages = 20

var fileLine = regexp.MustCompile(`^\s*【(图片|文件)】\s*(\S.*?)\s*$`)

// optionsLine is a reply's 【选项】 line (executor.OptionsMarker): the ways
// the owner may pick, split by 「｜」 (or |).
var optionsLine = regexp.MustCompile(`^\s*【选项】\s*(\S.*?)\s*$`)

// phoneOptions writes a reply's 【选项】 lines as what to reply with: the
// phone card has no buttons for them, the owner long-presses the card and
// sends one (对话 shows them as buttons). Lines in code blocks stay.
func phoneOptions(reply string) string {
	lines := strings.Split(reply, "\n")
	fence := ""
	for i, l := range lines {
		switch {
		case fence != "":
			if lark.ClosesFence(l, fence) {
				fence = ""
			}
		case lark.OpensFence(l) != "":
			fence = lark.OpensFence(l)
		default:
			if m := optionsLine.FindStringSubmatch(l); m != nil {
				var opts []string
				for _, o := range strings.FieldsFunc(m[1], func(r rune) bool { return r == '｜' || r == '|' }) {
					if o = strings.TrimSpace(o); o != "" {
						opts = append(opts, o)
					}
				}
				if len(opts) > 0 {
					lines[i] = "可以长按这张卡片回复：" + strings.Join(opts, " / ")
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

// extractFiles takes the 【图片】 and 【文件】 lines, alone on a line and
// outside code blocks, out of a reply.
func extractFiles(reply string) (string, []OutFile) {
	lines := strings.Split(reply, "\n")
	kept := lines[:0]
	var files []OutFile
	fence := ""
	for _, l := range lines {
		switch {
		case fence != "":
			if lark.ClosesFence(l, fence) {
				fence = ""
			}
		case lark.OpensFence(l) != "":
			fence = lark.OpensFence(l)
		default:
			if m := fileLine.FindStringSubmatch(l); m != nil {
				kind := "file"
				if m[1] == "图片" {
					kind = "image"
				}
				files = append(files, OutFile{Kind: kind, Path: m[2]})
				continue
			}
		}
		kept = append(kept, l)
	}
	return strings.TrimRight(strings.Join(kept, "\n"), "\n "), files
}

// limit is what one page may hold: characters of its text, bytes it adds
// to a Lark request (lark.TextCost) and tables. Zero is no limit.
type limit struct {
	runes, bytes, tables int
}

// segment is a line of the text, or the rest of a line cut at a page end
// (cont): a cut line is never read as a fence.
type segment struct {
	text string
	cont bool
}

// paginate cuts card markdown into pages at line ends: the first page
// within first, the others within rest. A line longer than a page is cut
// inside. A page that ends inside a fenced code block closes it, and the
// next page opens it again. At most maxPages pages are returned; cut is
// how many more there would have been.
func paginate(md string, first, rest limit) (pages []string, cut int) {
	segs := make([]segment, 0, strings.Count(md, "\n")+1)
	for _, l := range strings.Split(md, "\n") {
		segs = append(segs, segment{text: l})
	}
	nl := lark.TextCost("\n")
	lim := first
	var cur []string
	runes, bytes, tables, base := 0, 0, 0, 0
	fence, opener := "", ""
	add := func(l string) {
		if len(cur) > 0 {
			runes++
			bytes += nl
		}
		cur = append(cur, l)
		runes += utf8.RuneCountInString(l)
		bytes += lark.TextCost(l)
	}
	fits := func(r, b, t int) bool {
		return (lim.runes == 0 || r <= lim.runes) && (lim.bytes == 0 || b <= lim.bytes) && (lim.tables == 0 || t <= lim.tables)
	}
	total := 0
	flush := func() {
		if fence != "" {
			add(closer(fence))
		}
		total++
		if len(pages) < maxPages {
			pages = append(pages, strings.Join(cur, "\n"))
		}
		cur, runes, bytes, tables, base = nil, 0, 0, 0, 0
		lim = rest
		if fence != "" {
			add(opener)
			base = 1
		}
	}
	for i := 0; i < len(segs); {
		sg := segs[i]
		nf, no := fence, opener
		if !sg.cont {
			if fence == "" {
				if f := lark.OpensFence(sg.text); f != "" {
					nf, no = f, sg.text
				}
			} else if lark.ClosesFence(sg.text, fence) {
				nf = ""
			}
		}
		sepR, sepB := 0, 0
		if len(cur) > 0 {
			sepR, sepB = 1, nl
		}
		closeR, closeB := 0, 0
		if nf != "" {
			closeR, closeB = 1+len(closer(nf)), nl+lark.TextCost(closer(nf))
		}
		t := tables
		if fence == "" && nf == "" && !sg.cont && startsTable(segs, i) {
			t++
		}
		lr, lb := utf8.RuneCountInString(sg.text), lark.TextCost(sg.text)
		if fits(runes+sepR+lr+closeR, bytes+sepB+lb+closeB, t) {
			add(sg.text)
			fence, opener, tables = nf, no, t
			i++
			continue
		}
		if len(cur) > base {
			flush()
			continue
		}
		// The line alone does not fit an empty page: cut it.
		availR, availB := lim.runes-runes-sepR-closeR, lim.bytes-bytes-sepB-closeB
		head, tail := cutLine(sg.text, availR, availB, lim.runes == 0, lim.bytes == 0)
		add(head)
		if fence == "" {
			fence, opener = nf, no
		}
		segs[i] = segment{text: tail, cont: true}
		flush()
		if tail == "" {
			i++
		}
	}
	if len(cur) > base {
		total++
		if len(pages) < maxPages {
			pages = append(pages, strings.Join(cur, "\n"))
		}
	}
	return pages, total - len(pages)
}

// cutLine splits s after the most characters that fit availR characters
// and availB bytes (at least one character, so paging always moves on).
func cutLine(s string, availR, availB int, anyR, anyB bool) (string, string) {
	r, b := 0, 0
	for i, c := range s {
		cost := lark.TextCost(string(c))
		if i > 0 && (!anyR && r+1 > availR || !anyB && b+cost > availB) {
			return s[:i], s[i:]
		}
		r++
		b += cost
	}
	return s, ""
}

// closer is the line that closes a fence opened with marker.
func closer(marker string) string { return marker }

var delimiterRow = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)

// startsTable reports whether segment i is a table's header: it has a
// "|" and the next line is a delimiter row (| --- | --- |).
func startsTable(segs []segment, i int) bool {
	return i+1 < len(segs) && strings.Contains(segs[i].text, "|") && !segs[i+1].cont &&
		strings.Contains(segs[i+1].text, "-") && strings.Contains(segs[i+1].text, "|") && delimiterRow.MatchString(segs[i+1].text)
}
