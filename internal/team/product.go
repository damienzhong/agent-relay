package team

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"agentrelay/internal/redact"
)

// Products (P2.3.3): each develop step of a need is one product version
// (成品第 n 版). When the developer's report is accepted with 已完成, the
// version is recorded with the content digest of the developer's copy
// relative to what was exported (team_product), and the screenshots and
// recordings the report names (team_screen). The owner looks at it, marks
// feedback on its pictures (team_mark) and either sends the feedback back
// to the developer (a new develop step, from a copy of this version) or
// passes the experience: the version the owner saw goes to the module's
// tester in a test step (kind acceptance), in a copy of exactly that
// version, never the project's HEAD. A change that goes past the approved
// design is not a version: it goes back to the product member. Nothing
// here starts an AI: the team runner dispatches a ready auto attempt.

// StepTest is the kind of a need's test step (the independent tester).
const StepTest = "acceptance"

// Limits of a product version's media.
const (
	maxMedia = 12
	// MaxMedia bounds one screenshot or recording.
	MaxMedia = 100 << 20
	// MaxPhoneFile bounds one file sent to the phone.
	MaxPhoneFile = 20 << 20
	maxMarks     = 20
	maxShapes    = 20
)

var (
	videoTypes = map[string]string{".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime"}
	// Recordings the page cannot play.
	badVideo = map[string]bool{".avi": true, ".mkv": true, ".wmv": true, ".flv": true, ".3gp": true}
	// A file the report names: a name, or a path relative to the report's
	// folder (evidence/01-home.png). What it resolves to is checked by
	// resolveMedia: inside that folder, no link, no "..".
	slashesRE   = regexp.MustCompile(`/{2,}`)
	mediaFileRE = regexp.MustCompile(`(?i)((?:[\p{L}\p{N}._-]+/)*[\p{L}\p{N}._-]+\.(png|jpe?g|webp|gif|svg|mp4|webm|mov|avi|mkv|wmv|flv|3gp))`)
	versionNRE  = regexp.MustCompile(`第\s*(\d{1,3})\s*版|(?i)\bv(\d{1,3})\b|r(\d{1,3})\b`)
)

// MediaType is the content type of a product version's screenshot or
// recording the page shows ("" when it is not one).
func MediaType(name string) string {
	if t := ScreenType(name); t != "" {
		return t
	}
	return videoTypes[strings.ToLower(filepath.Ext(name))]
}

// Sources of a screenshot or recording, as the page labels them.
const (
	SourceReal   = "真实运行"
	SourceMock   = "模拟"
	SourceDesign = "设计示意"
)

func mediaSource(s string) string {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(s, "真实") || strings.Contains(s, "实际") || strings.Contains(s, "实测") || strings.Contains(l, "real"):
		return SourceReal
	case strings.Contains(s, "模拟") || strings.Contains(l, "mock") || strings.Contains(l, "sim"):
		return SourceMock
	case strings.Contains(s, "示意") || strings.Contains(s, "设计"):
		return SourceDesign
	}
	return ""
}

// Media is a screenshot or recording of a product version.
type Media struct {
	N    string `json:"n"`
	Name string `json:"name"`
	File string `json:"file"` // relative to the handoff folder
	SHA  string `json:"sha256,omitempty"`
	Size int64  `json:"size,omitempty"`
	// Kind: image or video.
	Kind string `json:"kind"`
	// Source: 真实运行, 模拟 or 设计示意 ("" when the report does not say).
	Source string `json:"source"`
	// Problem: why it cannot be shown (the page says so and falls back
	// to the screenshots): missing, format, large, replaced, unrecorded.
	Problem string `json:"problem,omitempty"`
}

// Try is the controlled local try (本机试用) of a product version: the
// test instance the developer names, opened only when its version,
// device, identity, environment and demo data all check out and it is on
// this Mac (a loopback address). AgentRelay never installs, signs in,
// connects to production or opens anything to the internet: Open is a
// link the owner opens.
type Try struct {
	Ready   bool      `json:"ready"`
	Open    string    `json:"open,omitempty"`
	Items   []TryItem `json:"items"`
	Missing []string  `json:"missing"`
}

// TryItem is one thing the local try is checked on.
type TryItem struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	OK      bool   `json:"ok"`
	Problem string `json:"problem,omitempty"`
}

// Shape is one mark on a picture: a box (from X1,Y1 to X2,Y2) or an arrow
// (pointing from X1,Y1 to X2,Y2), as fractions of the picture's own width
// and height, so it lands on the same place at any zoom or screen width.
type Shape struct {
	Kind string  `json:"kind"`
	X1   float64 `json:"x1"`
	Y1   float64 `json:"y1"`
	X2   float64 `json:"x2"`
	Y2   float64 `json:"y2"`
}

// Mark is one piece of the owner's feedback on a product version.
type Mark struct {
	ID     int64   `json:"id"`
	Path   string  `json:"path"`
	SHA    string  `json:"sha256"`
	Shapes []Shape `json:"shapes"`
	Text   string  `json:"text"`
	Sent   bool    `json:"sent"`
	At     int64   `json:"at"`
}

// Product is one product version of a need, as the owner sees it.
type Product struct {
	N       int    `json:"n"`
	Step    int64  `json:"step"`
	Attempt int64  `json:"attempt"`
	Design  int    `json:"design"`
	Member  string `json:"member"`
	Tool    string `json:"tool"`
	Model   string `json:"model"`
	// Verdict: 已完成, 未完成 or 超出设计 (the report's conclusion).
	Verdict string `json:"verdict"`
	// Digest identifies the version (recorded at delivery; "" when it is
	// not a version: not done, or past the design). Now is the copy's
	// digest as read now (the latest version only), Changed when it is
	// no longer the delivered one.
	Digest  string `json:"digest,omitempty"`
	Now     string `json:"now,omitempty"`
	Changed bool   `json:"changed,omitempty"`
	Copy    string `json:"copy,omitempty"`
	// What the report says: the change summary, the self-test (Tested:
	// run, passed or failed; Untested: simulated, not verified or
	// unknown, kept as they are), the media, the local try, the request
	// and response samples of a backend change and how to try it.
	Summary []string `json:"summary"`
	// Cover is its 验收要点逐条对照 (empty when the report has none).
	Cover    []Cover `json:"cover"`
	Tested   []Check `json:"tested"`
	Untested []Check `json:"untested"`
	Media    []Media `json:"media"`
	// NoVideo says why the recording cannot be played ("" when there is
	// one that can, or none was named).
	NoVideo string `json:"no_video,omitempty"`
	Try     *Try   `json:"try,omitempty"`
	Samples string `json:"samples,omitempty"`
	HowTo   string `json:"howto,omitempty"`
	// A read-only answer's ways to go on, advice and how it got there.
	Choices []ReadChoice `json:"choices,omitempty"`
	Advice  []string     `json:"advice,omitempty"`
	How     []string     `json:"how,omitempty"`
	Note    string       `json:"note,omitempty"`
	Path    string       `json:"path"`
	At      int64        `json:"at"`
	Marks   []Mark       `json:"marks"`
	// Decision is the owner's on this version (revise, approve or
	// redesign); Pass is the record of 通过体验 (version, time, channel).
	Decision *Decision `json:"decision,omitempty"`
}

// devReport is what a developer's report says besides its checks.
type devReport struct {
	verdict string
	summary []string
	media   []Media
	try     map[string]string
	tryAt   bool
	samples []string
	howto   []string
	note    string
	cover   []Cover
	// A read-only answer's sections (v27 17a): the ways to do what it did
	// not do (要你定), its advice (建议) and how it got there (怎么得出的).
	choices []ReadChoice
	advice  []string
	how     []string
}

// ReadChoice is one way a read-only answer offers for what it did not do:
// 「A：只挪产物；好撤回」 is Title A, Desc 只挪产物, Tag 好撤回.
type ReadChoice struct {
	Title string `json:"title"`
	Desc  string `json:"desc,omitempty"`
	Tag   string `json:"tag,omitempty"`
}

// readChoice reads one line of 要你定.
func readChoice(item string) ReadChoice {
	t, d, ok := strings.Cut(item, "：")
	if !ok {
		t, d, ok = strings.Cut(item, ":")
	}
	if !ok || utf8.RuneCountInString(t) > 24 {
		t, d = item, ""
	}
	c := ReadChoice{Title: clipRunes(strings.TrimSpace(t), 30), Desc: strings.TrimSpace(d)}
	for _, sep := range []string{"；", ";"} {
		if i := strings.LastIndex(c.Desc, sep); i >= 0 {
			if tag := strings.TrimSpace(c.Desc[i+len(sep):]); tag != "" && utf8.RuneCountInString(tag) <= 16 {
				c.Desc, c.Tag = strings.TrimSpace(c.Desc[:i]), strings.TrimRight(tag, "。")
			}
			break
		}
	}
	c.Desc = clipRunes(c.Desc, 160)
	return c
}

// Cover is one line of a delivery's 验收要点逐条对照: an acceptance point
// and the test or evidence for it ("" with Missing when not covered).
type Cover struct {
	Point   string `json:"point"`
	Proof   string `json:"proof"`
	Missing bool   `json:"missing,omitempty"`
}

// maxCover bounds the lines of 验收要点逐条对照 read.
const maxCover = 40

// coverLine reads a 验收要点逐条对照 line: 「要点：证据」; 未覆盖 (or
// nothing after the colon) marks it missing.
func coverLine(item string) (Cover, bool) {
	k, v, ok := strings.Cut(item, "：")
	if !ok {
		k, v, ok = strings.Cut(item, ":")
	}
	k, v = strings.TrimSpace(k), strings.TrimSpace(v)
	if !ok || k == "" || strings.HasPrefix(k, "|") {
		return Cover{}, false
	}
	c := Cover{Point: clipRunes(k, 200), Proof: clipRunes(v, 300)}
	c.Missing = v == "" || strings.HasPrefix(v, "未覆盖") || strings.HasPrefix(v, "没有覆盖") || strings.HasPrefix(v, "无")
	return c, true
}

// parseDev reads a developer's report: 改动摘要, 截图与录屏 (a table naming
// each file and where it comes from), 本机试用 (键：值 lines), 请求与响应样例
// and 怎么体验.
func parseDev(text string) devReport {
	var r devReport
	fields := reportFields(text)
	r.verdict, r.note = fields["结论"], clipRunes(oneLine(fields["补充"]), 200)
	r.try = map[string]string{}
	section, extra := "", ""
	fence := false
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if !fence && (strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### ")) {
			h := strings.TrimSpace(strings.TrimLeft(line, "#"))
			switch {
			case strings.Contains(h, "要你定") || strings.Contains(h, "需要你决定") || h == "做法":
				extra = "choices"
			case strings.Contains(h, "建议"):
				extra = "advice"
			case strings.Contains(h, "怎么得出"):
				extra = "how"
			default:
				extra = ""
			}
			if extra != "" {
				section = ""
				continue
			}
		} else if extra != "" && line != "" && !fence {
			item := clipRunes(bare(strings.TrimSpace(topBulletRE.ReplaceAllString(line, ""))), 300)
			switch {
			case item == "" || strings.HasPrefix(line, "|"):
			case extra == "choices" && len(r.choices) < 3:
				r.choices = append(r.choices, readChoice(item))
			case extra == "advice" && len(r.advice) < 8:
				r.advice = append(r.advice, item)
			case extra == "how" && len(r.how) < 12:
				r.how = append(r.how, item)
			}
			continue
		}
		if strings.HasPrefix(line, "```") {
			fence = !fence
			if section == "samples" {
				r.samples = append(r.samples, line)
			}
			continue
		}
		if !fence && (strings.HasPrefix(line, "## ") || line == "##") {
			h := strings.TrimSpace(strings.TrimLeft(line, "#"))
			switch {
			case strings.Contains(h, "逐条对照") || strings.Contains(h, "要点对照"):
				section = "cover"
			case strings.Contains(h, "改动") || h == "结论":
				section = "summary"
			case strings.Contains(h, "截图") || strings.Contains(h, "录屏"):
				section = "media"
			case strings.Contains(h, "试用"):
				section, r.tryAt = "try", true
			case strings.Contains(h, "样例"):
				section = "samples"
			case strings.Contains(h, "怎么体验") || strings.Contains(h, "如何体验"):
				section = "howto"
			default:
				section = ""
			}
			continue
		}
		if section == "samples" {
			if len(r.samples) < 120 {
				r.samples = append(r.samples, strings.TrimRight(raw, " \t"))
			}
			continue
		}
		if line == "" {
			continue
		}
		item := clipRunes(bare(strings.TrimSpace(strings.TrimLeft(line, "-*•·"))), 300)
		switch section {
		case "cover":
			if c, ok := coverLine(item); ok && len(r.cover) < maxCover {
				r.cover = append(r.cover, c)
			}
		case "summary":
			if t, ok := summaryItem(raw); ok && len(r.summary) < 20 {
				r.summary = append(r.summary, t)
			}
		case "howto":
			if len(r.howto) < 20 {
				r.howto = append(r.howto, item)
			}
		case "media":
			if m, ok := mediaLine(line); ok && len(r.media) < maxMedia {
				r.media = append(r.media, m)
			}
		case "try":
			k, v, ok := strings.Cut(item, "：")
			if !ok {
				k, v, ok = strings.Cut(item, ":")
			}
			if ok {
				k = strings.TrimSpace(bare(k))
				if _, seen := r.try[k]; !seen {
					r.try[k] = clipRunes(strings.TrimSpace(v), 200)
				}
			}
		}
	}
	return r
}

// mediaLine reads one row of 截图与录屏: | 01 | 首页 | 01-home.png | 真实运行 |.
func mediaLine(line string) (Media, bool) {
	var cs []string
	if strings.HasPrefix(line, "|") {
		cs = cells(line)
		if separator(cs) {
			return Media{}, false
		}
	} else {
		cs = []string{strings.TrimSpace(strings.TrimLeft(line, "-*•·"))}
	}
	var m Media
	var rest []string
	// A row can name a path in its description (「docs/images/x.png 现在用的图」)
	// and the screenshot in its own cell: the cell that is only a path is
	// the file, the other cells are text.
	pure := -1
	for i, c := range cs {
		c, _ = mediaCell(c)
		if loc := mediaFileRE.FindStringIndex(c); loc != nil && strings.Trim(c[:loc[0]]+c[loc[1]:], "/~.\\ ") == "" {
			pure = i
			break
		}
	}
	for i, c := range cs {
		var back bool
		c, back = mediaCell(c)
		if loc := mediaFileRE.FindStringIndex(c); loc != nil && m.File == "" && (pure < 0 || i == pure) {
			f := c[loc[0]:loc[1]]
			m.File = f
			if back {
				m.Problem = "backslash"
			}
			if loc[0] > 0 && strings.ContainsAny(c[loc[0]-1:loc[0]], "/~\\") {
				// An absolute or home path: never resolved inside the folder.
				m.File = "/" + f
			}
			if c = strings.TrimSpace(strings.Replace(c, f, "", 1)); c != "" {
				rest = append(rest, strings.Trim(c, "：:（）() "))
			}
			continue
		}
		if s := mediaSource(c); s != "" && m.Source == "" && utf8.RuneCountInString(c) <= 8 {
			m.Source = s
			continue
		}
		if c != "" {
			rest = append(rest, c)
		}
	}
	if m.File == "" {
		return Media{}, false
	}
	if len(rest) > 0 && len([]rune(rest[0])) <= 3 && strings.Trim(rest[0], "0123456789") == "" {
		m.N, rest = rest[0], rest[1:]
	}
	m.Name = clipRunes(strings.Join(rest, " "), 40)
	if m.Name == "" {
		m.Name = strings.TrimSuffix(filepath.Base(m.File), filepath.Ext(m.File))
	}
	return m, true
}

// mediaCell cleans one cell of a 截图与录屏 row: evidence//01-home.png is
// evidence/01-home.png; a backslash is not a separator here (back says so,
// and the file is not shown).
func mediaCell(c string) (string, bool) {
	c = bare(strings.Trim(c, "`"))
	back := strings.Contains(c, "\\") && mediaFileRE.MatchString(strings.ReplaceAll(c, "\\", "/"))
	if back {
		c = strings.ReplaceAll(c, "\\", "/")
	}
	return slashesRE.ReplaceAllString(c, "/"), back
}

// streamSum is the SHA-256 and size of a regular file inside root, not
// through a link, of at most limit bytes.
func streamSum(root, rel string, limit int64) (string, int64, error) {
	if err := walk(root, rel, false); err != nil {
		return "", 0, err
	}
	f, err := os.OpenFile(filepath.Join(root, rel), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", 0, ErrFile("不是普通文件。")
	}
	if fi.Size() > limit {
		return "", fi.Size(), errTooLarge
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	if err != nil {
		return "", 0, err
	}
	if n > limit {
		return "", n, errTooLarge
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

var errTooLarge = errors.New("file too large")

// resolveMedia finds the media of a develop step in its folder: each must
// be a file directly in it, a picture or a recording the page can play,
// of at most MaxMedia bytes.
func resolveMedia(handoff, dir string, media []Media) []Media {
	var out []Media
	for i, m := range media {
		if m.N == "" {
			m.N = fmt.Sprintf("%02d", i+1)
		}
		ext := strings.ToLower(filepath.Ext(m.File))
		m.Kind = "image"
		if videoTypes[ext] != "" || badVideo[ext] {
			m.Kind = "video"
		}
		name := filepath.Clean(m.File)
		if m.Problem == "backslash" {
			m.File = filepath.Join(dir, filepath.Base(name))
			out = append(out, m)
			continue
		}
		if !filepath.IsLocal(name) {
			// Absolute, home or ".." paths stay outside the delivery.
			m.File, m.Problem = filepath.Join(dir, filepath.Base(name)), "outside"
			out = append(out, m)
			continue
		}
		rel := filepath.Join(dir, name)
		m.File = rel
		if badVideo[ext] {
			m.Problem = "format"
			out = append(out, m)
			continue
		}
		sum, size, err := streamSum(handoff, rel, MaxMedia)
		switch {
		case errors.Is(err, errTooLarge):
			m.Problem, m.Size = "large", size
		case err != nil && throughLink(handoff, rel):
			m.Problem = "outside"
		case err != nil:
			m.Problem = "missing"
		default:
			m.SHA, m.Size = sum, size
		}
		out = append(out, m)
	}
	return out
}

// mediaProblem says in words why a medium cannot be shown.
func mediaProblem(m Media) string {
	what := "截图"
	if m.Kind == "video" {
		what = "录屏"
	}
	switch m.Problem {
	case "missing":
		return what + "「" + m.Name + "」的文件不见了"
	case "outside":
		return what + "「" + m.Name + "」不在交付说明所在的文件夹里（不能用绝对路径、链接或 ..），没有显示"
	case "backslash":
		return what + "「" + m.Name + "」的路径里有反斜杠 \\，请用 / 分隔路径，例如 evidence/01-home.png；没有显示"
	case "format":
		return what + "「" + m.Name + "」的格式（" + strings.TrimPrefix(strings.ToLower(filepath.Ext(m.File)), ".") + "）浏览器放不了，请用 MP4 或 WebM"
	case "large":
		return what + "「" + m.Name + "」超过 100 MB"
	case "replaced":
		return what + "「" + m.Name + "」在交付后被替换了"
	case "unrecorded":
		return what + "「" + m.Name + "」没有交付记录，无法核对"
	}
	return ""
}

// The local try's checks.
var (
	tryNames    = []string{"版本", "设备", "身份", "环境", "演示数据"}
	prodWordRE  = regexp.MustCompile(`(?i)生产|线上|正式|prod|production|live`)
	envOKRE     = regexp.MustCompile(`(?i)本地|本机|测试|模拟|隔离|local|test|staging|dev|sandbox|mock`)
	demoRE      = regexp.MustCompile(`(?i)演示|合成|模拟|示例|测试|假|demo|mock|fake|sample|synthetic|test`)
	noValueRE   = regexp.MustCompile(`^(无|没有|未知|不知道|待定|未核对|n/?a|none|unknown|-+|—+)$`)
	loopbackRE  = regexp.MustCompile(`^(127(\.\d{1,3}){3}|localhost|\[::1\])$`)
	tryOpenKeys = []string{"打开方式", "地址", "入口", "链接"}
)

// checkTry checks the local try of product version n.
func checkTry(n int, kv map[string]string) *Try {
	t := &Try{Items: []TryItem{}, Missing: []string{}}
	for _, name := range tryNames {
		v := strings.TrimSpace(kv[name])
		it := TryItem{Name: name, Value: v}
		switch {
		case v == "" || noValueRE.MatchString(strings.ToLower(v)):
			it.Problem = "没写"
		case name == "版本":
			got := 0
			if m := versionNRE.FindStringSubmatch(v); m != nil {
				for _, g := range m[1:] {
					if g != "" {
						got, _ = strconv.Atoi(g)
						break
					}
				}
			}
			if got != n {
				it.Problem = fmt.Sprintf("写的是「%s」，这一版是成品第 %d 版", clipRunes(v, 40), n)
			}
		case name == "身份":
			if prodWordRE.MatchString(v) || !demoRE.MatchString(v) {
				it.Problem = "没写明是测试或演示身份"
			}
		case name == "环境":
			if prodWordRE.MatchString(v) {
				it.Problem = "是生产或线上环境，不能用来试用"
			} else if !envOKRE.MatchString(v) {
				it.Problem = "没写明是本地或测试环境"
			}
		case name == "演示数据":
			if prodWordRE.MatchString(v) || !demoRE.MatchString(v) {
				it.Problem = "没写明是演示或合成数据"
			}
		}
		it.OK = it.Problem == ""
		if !it.OK {
			t.Missing = append(t.Missing, name)
		}
		t.Items = append(t.Items, it)
	}
	open := ""
	for _, k := range tryOpenKeys {
		if v := strings.TrimSpace(kv[k]); v != "" {
			open = v
			break
		}
	}
	it := TryItem{Name: "打开方式", Value: open}
	if u, err := url.Parse(open); open == "" {
		it.Problem = "没写测试实例的本机地址"
	} else if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !loopbackRE.MatchString(u.Hostname()) || u.User != nil {
		it.Problem = "只能打开这台 Mac 上的测试实例（127.0.0.1 或 localhost），不开放公网、不连别的机器"
	} else {
		t.Open = u.String()
	}
	it.OK = it.Problem == ""
	if !it.OK {
		t.Missing = append(t.Missing, "打开方式")
	}
	t.Items = append(t.Items, it)
	t.Ready = len(t.Missing) == 0
	if !t.Ready {
		t.Open = ""
	}
	return t
}

// changesOf compares a copy (rel, in the handoff folder) with the manifest
// of what was exported into it: the changes, sorted, and their digest,
// which identifies the content of the version (the same changes are the
// same version wherever the copy is). ok is false without a manifest.
func changesOf(handoff, rel string) (changed []string, sum string, ok bool) {
	var manifest map[string]string
	if _, b, _, err := readFileMax(handoff, manifestOf(rel), maxManifest); err == nil {
		_ = json.Unmarshal(b, &manifest)
	}
	if manifest == nil {
		return nil, "", false
	}
	root := filepath.Join(handoff, rel)
	seen := map[string]bool{}
	type change struct{ op, name, sum string }
	var all []change
	files := 0
	_ = filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name, _ := filepath.Rel(root, path)
		if e.IsDir() {
			if path != root && skipDir(e.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if files++; files > maxSnapshotFiles || !e.Type().IsRegular() {
			return nil
		}
		seen[name] = true
		s, _, err := streamSum(root, name, maxSnapshotBytes)
		if err != nil {
			s = "unreadable"
		}
		if old, ok := manifest[name]; !ok {
			all = append(all, change{"新增", name, s})
		} else if s != old {
			all = append(all, change{"修改", name, s})
		}
		return nil
	})
	for name := range manifest {
		if !seen[name] {
			all = append(all, change{"删除", name, ""})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].name < all[j].name || all[i].name == all[j].name && all[i].op < all[j].op
	})
	h := sha256.New()
	for _, c := range all {
		changed = append(changed, c.op+" "+c.name)
		fmt.Fprintf(h, "%s\x00%s\x00%s\n", c.op, c.name, c.sum)
	}
	sort.Strings(changed)
	return changed, "sha256:" + hex.EncodeToString(h.Sum(nil)), true
}

// skipDir: folders of a copy that are not part of the delivered content.
func skipDir(name string) bool {
	return name == ".git" || name == "node_modules" || name == "build" || name == ".dart_tool"
}

// cloneAt copies the copy src (relative to the handoff folder) into the
// first free name of names, with src's manifest (what was exported from
// the project, not what src holds now) and done mark: the next develop
// step goes on from this version, a test step tests exactly this version.
// Folders that are not delivered content (skipDir) stay behind.
func cloneAt(ctx context.Context, env Env, src string, names []string, mark, dir string) (string, error) {
	_, manifest, _, err := ReadFile(env.Handoff, manifestOf(src))
	if err != nil {
		return "", Invalid("读不到上一版副本的导出清单，没法接着它做：" + err.Error())
	}
	for _, rel := range names {
		dst := filepath.Join(env.Handoff, rel)
		if _, err := os.Lstat(dst); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := walk(env.Handoff, rel, true); err != nil {
			return "", err
		}
		if err := os.Mkdir(dst, 0o700); err != nil {
			return "", Invalid("没能在任务目录里建副本：" + err.Error())
		}
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(tarDir(ctx, filepath.Join(env.Handoff, src), pw)) }()
		xerr := extract(pr, dst, nil)
		pr.CloseWithError(errors.New("stopped"))
		if xerr != nil {
			return "", Invalid("没能复制上一版的副本：" + xerr.Error())
		}
		if _, _, err := Publish(env.Handoff, manifestOf(rel), manifest); err != nil {
			return "", err
		}
		if _, _, err := Publish(env.Handoff, doneMark(rel)+".txt", []byte(mark+"\n")); err != nil {
			return "", err
		}
		return rel, nil
	}
	return "", Invalid("任务目录里留着好几份没复制完的副本，请检查 " + filepath.Join(env.Handoff, dir) + " 后重新核对。")
}

// tarDir writes root's folders, regular files and links as a tar stream.
func tarDir(ctx context.Context, root string, w io.Writer) error {
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name, _ := filepath.Rel(root, path)
		if path == root {
			return nil
		}
		if e.IsDir() && skipDir(e.Name()) {
			return filepath.SkipDir
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case fi.IsDir():
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: 0o755})
		case fi.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target})
		case fi.Mode().IsRegular():
			f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: int64(fi.Mode().Perm()), Size: fi.Size()}); err != nil {
				return err
			}
			_, err = io.Copy(tw, io.LimitReader(f, fi.Size()))
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

// stepWork is w as of another step of the same task (for its folders).
func stepWork(w *Work, s *Step) *Work {
	c := *w
	c.Step = s
	return &c
}

// devInput is the input of a develop step: the approved design version,
// the commit its first copy was exported from, and the product version it
// goes on from (0: a fresh copy of the commit).
func devInput(design int, commit string, from int) string {
	in := fmt.Sprintf("design-v%d@%s", design, commit)
	if from > 0 {
		in += fmt.Sprintf("@r%d", from)
	}
	return in
}

// devFrom is the product version a develop step goes on from (0: none).
func devFrom(s *Step) int {
	parts := strings.Split(s.Input, "@")
	if len(parts) < 3 {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimPrefix(parts[2], "r"))
	return n
}

// testInput is the input of a test step: the product version and its
// digest.
func testInput(n int, sum string) string { return fmt.Sprintf("product-r%d@%s", n, sum) }

// testOf is the product version and digest a test step tests.
func testOf(s *Step) (int, string) {
	v, sum, _ := strings.Cut(s.Input, "@")
	n, _ := strconv.Atoi(strings.TrimPrefix(v, "product-r"))
	return n, sum
}

// productRec is what an accepted developer's report records (read before
// the transaction).
type productRec struct {
	ok     bool // a version: 已完成, with its copy and manifest
	digest string
	copy   string
	design int
	media  []Media
}

// productRecord reads what an accepted developer's report records: for
// 已完成 the digest of the copy and the media it names.
func productRecord(env Env, w *Work, text string) productRec {
	if w.SourceKind != "need" || w.Step.Kind != StepDevelop || env.Handoff == "" {
		return productRec{}
	}
	r := parseDev(text)
	v, base := devBase(w.Step)
	rec := productRec{design: v}
	if r.verdict != "已完成" {
		return rec
	}
	rel, ok := copyAt(env.Handoff, copyNames(w), base)
	if !ok {
		return rec
	}
	if _, sum, ok := changesOf(env.Handoff, rel); ok {
		rec.ok, rec.digest, rec.copy = true, sum, rel
	}
	for _, m := range resolveMedia(env.Handoff, needDir(w), r.media) {
		if m.Problem == "" {
			rec.media = append(rec.media, m)
		}
	}
	return rec
}

// recordProduct records a product version in the report's transaction.
func recordProduct(ctx context.Context, tx *sql.Tx, w *Work, rec productRec, origin string, now int64) error {
	if !rec.ok {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO team_product(task_id,step_id,n,digest,copy,design,at) VALUES(?,?,?,?,?,?,?)",
		w.ID, w.Step.ID, w.Step.Round, rec.digest, rec.copy, rec.design, now); err != nil {
		return err
	}
	if err := artifact(ctx, tx, w.ID, w.Step.ID, w.Step.Attempt.ID, "delivery", rec.copy, strings.TrimPrefix(rec.digest, "sha256:"), 0, origin, false, now); err != nil {
		return err
	}
	for _, m := range rec.media {
		if _, err := tx.ExecContext(ctx, `INSERT INTO team_screen(task_id,step_id,attempt_id,path,sha256,at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(step_id,path) DO UPDATE SET attempt_id=excluded.attempt_id,sha256=excluded.sha256,at=excluded.at`,
			w.ID, w.Step.ID, w.Step.Attempt.ID, m.File, m.SHA, now); err != nil {
			return err
		}
	}
	return nil
}

// productsOf are the product versions (develop steps with an accepted
// report) of a need, oldest first, with the owner's marks and decision on
// each. The latest one's copy is read again (Now, Changed).
func productsOf(ctx context.Context, q querier, w *Work, handoff string) ([]Product, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.id,s.round,s.member,s.input_version,COALESCE(r.attempt_id,0),COALESCE(r.path,''),COALESCE(r.at,0),
 COALESCE(p.digest,''),COALESCE(p.copy,'')
 FROM team_step s JOIN team_artifact r ON r.id=(SELECT MAX(id) FROM team_artifact WHERE step_id=s.id AND kind='report' AND late=0)
 LEFT JOIN team_product p ON p.step_id=s.id
 WHERE s.task_id=? AND s.kind='develop' ORDER BY s.round`, w.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Product{}
	var inputs []string
	for rows.Next() {
		var p Product
		var snap, input string
		if err := rows.Scan(&p.Step, &p.N, &snap, &input, &p.Attempt, &p.Path, &p.At, &p.Digest, &p.Copy); err != nil {
			return nil, err
		}
		var m Member
		_ = json.Unmarshal([]byte(snap), &m)
		p.Member, p.Tool, p.Model = m.Name, m.Tool, m.Model
		out = append(out, p)
		inputs = append(inputs, input)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		p := &out[i]
		p.Design, _ = devBase(&Step{Input: inputs[i]})
		copyRel := p.Copy
		if p.Copy != "" && handoff != "" {
			p.Copy = filepath.Join(handoff, p.Copy)
		}
		dec, err := decisionOf(ctx, q, p.Step)
		if err != nil {
			return nil, err
		}
		p.Decision = dec
		if p.Marks, err = marksOf(ctx, q, p.Step); err != nil {
			return nil, err
		}
		if handoff == "" {
			continue
		}
		rel, b, _, rerr := ReadFile(handoff, p.Path)
		if rerr != nil {
			continue
		}
		p.Path = filepath.Join(handoff, rel)
		r := parseDev(string(b))
		p.Verdict, p.Summary, p.Note, p.Cover = r.verdict, r.summary, r.note, r.cover
		p.Choices, p.Advice, p.How = r.choices, r.advice, r.how
		if p.Cover == nil {
			p.Cover = []Cover{}
		}
		if p.Summary == nil {
			p.Summary = []string{}
		}
		checks, _, _ := ParseEvidence(string(b))
		p.Tested, p.Untested = []Check{}, []Check{}
		for _, c := range checks {
			if c.Result == Measured || c.Result == Failed {
				p.Tested = append(p.Tested, c)
			} else {
				p.Untested = append(p.Untested, c)
			}
		}
		dir := filepath.Dir(rel)
		p.Media = resolveMedia(handoff, dir, r.media)
		if err := recordedMedia(ctx, q, p.Step, p.Media); err != nil {
			return nil, err
		}
		p.NoVideo = noVideo(p.Media)
		if p.Media == nil {
			p.Media = []Media{}
		}
		if r.tryAt {
			p.Try = checkTry(p.N, r.try)
		}
		p.Samples = clipRunes(strings.TrimSpace(strings.Join(r.samples, "\n")), 4000)
		p.HowTo = clipRunes(strings.Join(r.howto, "\n"), 1000)
		if i == len(out)-1 && p.Digest != "" {
			if _, sum, ok := changesOf(handoff, copyRel); ok {
				p.Now, p.Changed = sum, sum != p.Digest
			} else {
				p.Changed = true
			}
		}
	}
	return out, nil
}

// recordedMedia checks media against what was recorded at delivery.
func recordedMedia(ctx context.Context, q querier, step int64, media []Media) error {
	rows, err := q.QueryContext(ctx, "SELECT path,sha256 FROM team_screen WHERE step_id=?", step)
	if err != nil {
		return err
	}
	defer rows.Close()
	at := map[string]string{}
	for rows.Next() {
		var path, sum string
		if err := rows.Scan(&path, &sum); err != nil {
			return err
		}
		at[path] = sum
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range media {
		m := &media[i]
		if m.Problem != "" {
			continue
		}
		sum, ok := at[m.File]
		switch {
		case !ok:
			m.Problem = "unrecorded"
		case sum != m.SHA:
			m.Problem = "replaced"
		}
	}
	return nil
}

// noVideo says why no recording can be played ("" when one can, or none
// was named).
func noVideo(media []Media) string {
	var why []string
	for _, m := range media {
		if m.Kind != "video" {
			continue
		}
		if m.Problem == "" {
			return ""
		}
		why = append(why, mediaProblem(m))
	}
	if len(why) == 0 {
		return ""
	}
	return strings.Join(why, "；") + "。先看截图。"
}

// decisionOf is the owner's decision on a step (nil when none).
func decisionOf(ctx context.Context, q querier, step int64) (*Decision, error) {
	var dec Decision
	var answers string
	err := q.QueryRowContext(ctx, "SELECT kind,channel,text,screen,answers,at FROM team_decision WHERE step_id=?", step).Scan(&dec.Kind, &dec.Channel, &dec.Text, &dec.Screen, &answers, &dec.At)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &dec, nil
}

// marksOf are the owner's marks on a product version, oldest first.
func marksOf(ctx context.Context, q querier, step int64) ([]Mark, error) {
	rows, err := q.QueryContext(ctx, "SELECT id,path,sha256,shapes,text,sent,at FROM team_mark WHERE step_id=? ORDER BY id", step)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mark{}
	for rows.Next() {
		var m Mark
		var shapes string
		if err := rows.Scan(&m.ID, &m.Path, &m.SHA, &shapes, &m.Text, &m.Sent, &m.At); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(shapes), &m.Shapes)
		if m.Shapes == nil {
			m.Shapes = []Shape{}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// latestProduct is the newest develop step's round of a need (0 when none).
func latestProduct(ctx context.Context, q querier, task int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, "SELECT COALESCE(MAX(round),0) FROM team_step WHERE task_id=? AND kind='develop'", task).Scan(&n)
	return n, err
}

// MarkIn is a piece of feedback the owner adds to a product version (a
// draft until the feedback is sent), or removes (Remove, by ID; ID 0
// removes every draft of the version: 清除).
type MarkIn struct {
	Task    int64   `json:"task"`
	Step    int64   `json:"step"`
	Path    string  `json:"path"`
	Shapes  []Shape `json:"shapes"`
	Text    string  `json:"text"`
	Request string  `json:"request"`
	Remove  bool    `json:"remove"`
	ID      int64   `json:"id"`
}

// SaveMark adds (or removes) a draft piece of feedback on a product
// version. A repeated request is applied once. Nothing is sent and no AI
// is called: drafts wait until the owner sends the feedback.
func SaveMark(ctx context.Context, db *sql.DB, env Env, teamID int64, in MarkIn) (int64, error) {
	if !requestRE.MatchString(in.Request) {
		return 0, Invalid("请求无效，请刷新页面后重试。")
	}
	w, err := load(ctx, db, in.Task)
	if err != nil {
		return 0, err
	}
	if w.TeamID != teamID || w.SourceKind != "need" {
		return 0, Invalid("找不到这个协作任务，请刷新。")
	}
	var id int64
	if err := db.QueryRowContext(ctx, "SELECT id FROM team_mark WHERE request=?", in.Request).Scan(&id); err == nil {
		return id, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if in.Step != w.Step.ID || w.Step.Kind != StepDevelop || w.State != "pending" {
		return 0, Invalid("这一版已经处理过或有了新版，标注只能加在等你体验的最新一版上。请刷新。")
	}
	if dec, err := decisionOf(ctx, db, w.Step.ID); err != nil || dec != nil {
		if err != nil {
			return 0, err
		}
		return 0, Invalid("这一版已经处理过了，不能再加标注。")
	}
	if in.Remove {
		q, args := "DELETE FROM team_mark WHERE step_id=? AND sent=0", []any{w.Step.ID}
		if in.ID != 0 {
			q, args = q+" AND id=?", append(args, in.ID)
		}
		_, err := db.ExecContext(ctx, q, args...)
		return 0, err
	}
	in.Text = strings.TrimSpace(in.Text)
	if utf8.RuneCountInString(in.Text) > 500 || !printable(strings.ReplaceAll(in.Text, "\n", " ")) {
		return 0, Invalid("每条反馈最多 500 个字。")
	}
	if len(in.Shapes) == 0 && in.Text == "" {
		return 0, Invalid("请在图上框选或画箭头，或者写一句要改什么。")
	}
	if len(in.Shapes) > maxShapes {
		return 0, Invalid(fmt.Sprintf("一张图最多 %d 个标注。", maxShapes))
	}
	for i := range in.Shapes {
		s := &in.Shapes[i]
		if s.Kind != "box" && s.Kind != "arrow" {
			return 0, Invalid("标注只能是框选或箭头。")
		}
		for _, v := range []*float64{&s.X1, &s.Y1, &s.X2, &s.Y2} {
			if math.IsNaN(*v) || *v < 0 || *v > 1 {
				return 0, Invalid("标注超出了图片范围，请重新画。")
			}
			*v = math.Round(*v*10000) / 10000
		}
		if s.Kind == "box" {
			s.X1, s.X2 = math.Min(s.X1, s.X2), math.Max(s.X1, s.X2)
			s.Y1, s.Y2 = math.Min(s.Y1, s.Y2), math.Max(s.Y1, s.Y2)
		}
		if math.Abs(s.X2-s.X1) < 0.002 && math.Abs(s.Y2-s.Y1) < 0.002 {
			return 0, Invalid("标注太小了，请拖出一个框或一支箭头。")
		}
	}
	if err := env.Folder(); err != nil {
		return 0, err
	}
	// The picture: one this version delivered, as delivered.
	var sum string
	err = db.QueryRowContext(ctx, "SELECT sha256 FROM team_screen WHERE step_id=? AND path=?", w.Step.ID, filepath.Clean(in.Path)).Scan(&sum)
	if errors.Is(err, sql.ErrNoRows) || ScreenType(in.Path) == "" {
		return 0, Invalid("只能在这一版交付的截图上标注。")
	}
	if err != nil {
		return 0, err
	}
	if now, _, err := streamSum(env.Handoff, filepath.Clean(in.Path), MaxMedia); err != nil || now != sum {
		return 0, Invalid("这张截图在交付后改过或不见了，不能在上面标注。")
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_mark WHERE step_id=?", w.Step.ID).Scan(&n); err != nil {
		return 0, err
	}
	if n >= maxMarks {
		return 0, Invalid(fmt.Sprintf("一版最多 %d 条反馈。", maxMarks))
	}
	var digest string
	_ = db.QueryRowContext(ctx, "SELECT digest FROM team_product WHERE step_id=?", w.Step.ID).Scan(&digest)
	b, _ := json.Marshal(in.Shapes)
	r, err := db.ExecContext(ctx, "INSERT INTO team_mark(task_id,step_id,digest,path,sha256,shapes,text,request,at) VALUES(?,?,?,?,?,?,?,?,?)",
		w.ID, w.Step.ID, digest, filepath.Clean(in.Path), sum, string(b), in.Text, in.Request, env.now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			_ = db.QueryRowContext(ctx, "SELECT id FROM team_mark WHERE request=?", in.Request).Scan(&id)
			return id, nil
		}
		return 0, err
	}
	return r.LastInsertId()
}

// AutoPass passes the experience of a product version by itself for a
// need with no design (小改动, 修问题): a finished version (已完成) of the
// need's current develop step goes on to the tester, once (the decision's
// request is derived from the step). A problem that stops it (no QA
// member, the copy changed) leaves the version waiting for the owner, with
// the reason in the handoff log.
func AutoPass(ctx context.Context, db *sql.DB, env Env, task int64) error {
	w, err := load(ctx, db, task)
	if err != nil || w.SourceKind != "need" || !direct(w) || alone(w) || w.Step == nil || w.Step.Kind != StepDevelop {
		return err // 一个人干: the owner looks at the result
	}
	if w.State != "pending" || w.Step.State != "reported" || env.Folder() != nil || readOnly(w) {
		return nil // a version that changed nothing: the owner reads it
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return err
	}
	done := false
	for _, pr := range products {
		done = done || pr.Step == w.Step.ID && pr.Verdict == "已完成"
	}
	if !done {
		return nil // 未完成 or 超出设计: the owner decides
	}
	_, err = DecideProduct(ctx, db, env, w.TeamID, Decide{Task: w.ID, Step: w.Step.ID, Kind: "approve", Request: fmt.Sprintf("auto-product-%d", w.Step.ID), Channel: "auto"})
	var bad Invalid
	if errors.As(err, &bad) {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if e := event(ctx, tx, w.ID, w.Step.ID, 0, "auto_hold", "", "按「"+NeedFlowNames[w.NeedFlow]+"」走，这一版本该自动交给验收，但没能交："+string(bad)+"这一版等你处理。", env.now()); e != nil {
			return e
		}
		return tx.Commit()
	}
	return err
}

// DecideProduct records the owner's decision on a product version and
// starts what follows: revise (反馈修改: the developer makes the next
// version from a copy of this one, with the marks and the words), approve
// (通过体验，交给测试: the module's tester tests exactly this version) or
// redesign (the developer's change went past the approved design: the
// product member makes the next design version). Each version takes one
// decision: an old version (the phone's old card, the console's old page),
// a repeated tap or the other end deciding first does nothing and says so.
// Passing the experience is not a quality pass and authorises no merge,
// release or wider permission.
func DecideProduct(ctx context.Context, db *sql.DB, env Env, teamID int64, d Decide) (Decided, error) {
	if !requestRE.MatchString(d.Request) {
		return Decided{}, Invalid("请求无效，请刷新页面后重试。")
	}
	if channelNames[d.Channel] == "" {
		d.Channel = "console"
	}
	if d.Kind != "approve" && d.Kind != "revise" && d.Kind != "redesign" {
		return Decided{}, Invalid("无法识别这项操作。")
	}
	w, err := load(ctx, db, d.Task)
	if err != nil {
		return Decided{}, err
	}
	if teamID != 0 && w.TeamID != teamID {
		return Decided{}, Invalid("找不到这个协作任务，请刷新。")
	}
	if w.SourceKind != "need" {
		return Decided{}, Invalid("这个任务没有成品可以体验。")
	}
	latest, err := latestProduct(ctx, db, w.ID)
	if err != nil {
		return Decided{}, err
	}
	var seen int64
	if err := db.QueryRowContext(ctx, "SELECT step_id FROM team_decision WHERE request=?", d.Request).Scan(&seen); err == nil {
		var round int
		_ = db.QueryRowContext(ctx, "SELECT round FROM team_step WHERE id=?", seen).Scan(&round)
		t, _, err := productDecided(ctx, db, seen, round, latest)
		return Decided{Done: true, Text: strings.Replace(t, "，这次没有再做", "", 1), Latest: latest}, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Decided{}, err
	}
	var round int
	var kind, input, snap string
	err = db.QueryRowContext(ctx, "SELECT round,kind,input_version,member FROM team_step WHERE id=? AND task_id=?", d.Step, w.ID).Scan(&round, &kind, &input, &snap)
	if errors.Is(err, sql.ErrNoRows) || kind != StepDevelop {
		return Decided{}, Invalid("找不到这一版成品，请刷新。")
	}
	if err != nil {
		return Decided{}, err
	}
	if t, ok, err := productDecided(ctx, db, d.Step, round, latest); ok || err != nil {
		return Decided{Text: t, Latest: latest}, err
	}
	if round != latest || d.Step != w.Step.ID {
		return Decided{Text: fmt.Sprintf("成品第 %d 版已失效：研发已经交了第 %d 版。旧版不能再送测或反馈，本次操作没有推进，请看第 %d 版。", round, latest, latest), Latest: latest}, nil
	}
	if w.State != "pending" || w.Step.State != "reported" {
		return Decided{Text: fmt.Sprintf("成品第 %d 版现在是「%s」，还不能做这一步。", round, needStateName(w)), Latest: latest}, nil
	}
	if err := env.Folder(); err != nil {
		return Decided{}, err
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return Decided{}, err
	}
	var cur *Product
	for i := range products {
		if products[i].Step == d.Step {
			cur = &products[i]
		}
	}
	if cur == nil || cur.Verdict == "" {
		return Decided{}, Invalid("读不到这一版的交付说明，请刷新。")
	}
	var dev Member
	_ = json.Unmarshal([]byte(snap), &dev)
	design, commit := devBase(&Step{Input: input})
	var next *Member
	var stepKind, stepInput, text, answers, sha string
	stepRound := 0
	sha = cur.Digest
	if sha == "" {
		sha = "report:" + cur.Path
	}
	var drafts []Mark
	switch d.Kind {
	case "approve":
		if research(w) {
			if cur.Verdict != "已完成" {
				return Decided{}, Invalid("调研成员说这份报告没做完，不能收下。请反馈修改，让它接着做。")
			}
			return researchDone(ctx, db, env, w, d, round, cur)
		}
		if cur.Digest == EmptyChanges {
			return Decided{}, Invalid("这一版没有改任何文件，没有可以送测或合进 main 的东西。选一种做法交给团队，或者点「就这样」结束。")
		}
		switch {
		case cur.Verdict == "超出设计":
			return Decided{}, Invalid("研发说这一版超出了已批准的设计，不能当成新版送测。请交产品改设计，或让研发按已批准的设计重做。")
		case cur.Verdict != "已完成":
			return Decided{}, Invalid("这一版研发没有做完，不能送测。")
		case cur.Digest == "":
			return Decided{}, Invalid("这一版是升级前交付的（或找不到研发副本），没有记下版本摘要，没法锁定送测内容。请反馈修改，让研发重新交一版。")
		case cur.Changed:
			return Decided{}, Invalid(fmt.Sprintf("成品第 %d 版的研发副本在交付后改过（交付时 %s，现在 %s），送测内容和你体验的不一样了。本次没有送测；请让研发重新交一版。", round, short(cur.Digest), short(cur.Now)))
		}
		if solo(w) {
			return soloPass(ctx, db, env, w, d, round, cur)
		}
		if next, err = memberOfRole(ctx, db, w.TeamID, w.ModuleID, "qa"); err != nil {
			return Decided{}, err
		}
		if next == nil {
			return Decided{}, Invalid("这个模块还没有独立验收成员，没法交给测试。请先在「成员与会话」里添加质量成员。")
		}
		if p := sameSession(ctx, db, w.ID, *next, dev); p != "" {
			return Decided{}, Invalid(p)
		}
		if p := memberCheck(ctx, db, env, w.ID, *next); p != "" {
			return Decided{}, Invalid("质量成员现在用不了：" + p)
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*)+1 FROM team_step WHERE task_id=? AND kind=?", w.ID, StepTest).Scan(&n); err != nil {
			return Decided{}, err
		}
		stepKind, stepRound, stepInput = StepTest, n, testInput(round, cur.Digest)
		text = fmt.Sprintf("你在%s通过了成品第 %d 版的体验（摘要 %s），交给「%s」独立测试。体验通过不等于质量通过，本次不含合并、发布或上线授权。",
			channelNames[d.Channel], round, short(cur.Digest), next.Name)
		if d.Channel == "auto" {
			text = fmt.Sprintf("按「%s」走，研发交了成品第 %d 版（摘要 %s），自动交给「%s」独立测试。不含合并、发布或上线授权。",
				NeedFlowNames[w.NeedFlow], round, short(cur.Digest), next.Name)
		}
	case "revise":
		d.Text = strings.TrimSpace(d.Text)
		if utf8.RuneCountInString(d.Text) > 1000 || !printable(strings.ReplaceAll(d.Text, "\n", " ")) {
			return Decided{}, Invalid("修改意见最多 1000 个字。")
		}
		for _, m := range cur.Marks {
			if !m.Sent {
				if sum, _, err := streamSum(env.Handoff, m.Path, MaxMedia); err != nil || sum != m.SHA {
					return Decided{}, Invalid("标注所在的截图「" + filepath.Base(m.Path) + "」在交付后改过或不见了，本次没有发出。请删掉这条标注后再发。")
				}
				drafts = append(drafts, m)
			}
		}
		if len(drafts) == 0 && d.Text == "" {
			return Decided{}, Invalid("请先在截图上标注，或写清楚要改什么。")
		}
		lead := "dev"
		if research(w) {
			lead = "research"
		}
		if next, err = memberOfRole(ctx, db, w.TeamID, w.ModuleID, lead); err != nil {
			return Decided{}, err
		}
		if next == nil && research(w) {
			return Decided{}, Invalid("这个模块没有调研成员了，没法出下一版。请先在「成员」里招一位调研。")
		}
		if next == nil {
			return Decided{}, Invalid("这个模块没有研发成员了，没法出下一版。请先在「成员与会话」里添加研发成员。")
		}
		from := 0
		if cur.Digest != "" {
			from = round
		}
		stepKind, stepRound, stepInput = StepDevelop, round+1, devInput(design, commit, from)
		ids := []int64{}
		for _, m := range drafts {
			ids = append(ids, m.ID)
		}
		b, _ := json.Marshal(ids)
		answers = string(b)
		text = fmt.Sprintf("你在%s对成品第 %d 版提出了修改（%d 条标注%s），交给「%s」出第 %d 版。只带截图、标注和文字，不带其他会话记录；新版仍由你体验。",
			channelNames[d.Channel], round, len(drafts), map[bool]string{true: "和一段说明", false: ""}[d.Text != ""], next.Name, round+1)
		if d.Channel == "auto" {
			text = fmt.Sprintf("交给你之前，AgentRelay 先核对了成品第 %d 版的交付说明，发现格式问题，自动退给「%s」只改交付说明，出第 %d 版。只退这一次；代码没动。", round, next.Name, round+1)
		}
	case "redesign":
		if direct(w) {
			return Decided{}, Invalid("这件事按「" + NeedFlowNames[w.NeedFlow] + "」走，没有设计稿可改。要先出设计稿，请取消它，按「新功能」重新交；或者反馈修改，让研发按你的话缩小改动。")
		}
		if cur.Verdict != "超出设计" {
			return Decided{}, Invalid("只有研发说超出了已批准设计的那一版，才交产品改设计。")
		}
		d.Text = strings.TrimSpace(d.Text)
		if utf8.RuneCountInString(d.Text) > 1000 || !printable(strings.ReplaceAll(d.Text, "\n", " ")) {
			return Decided{}, Invalid("补充说明最多 1000 个字。")
		}
		if next, err = memberOfRole(ctx, db, w.TeamID, w.ModuleID, "product"); err != nil {
			return Decided{}, err
		}
		if next == nil {
			return Decided{}, Invalid("这个模块没有产品成员了，没法改设计。请先在「成员与会话」里添加产品成员。")
		}
		v, err := latestDesign(ctx, db, w.ID)
		if err != nil {
			return Decided{}, err
		}
		stepKind, stepRound, stepInput = StepDesign, v+1, fmt.Sprintf("design-v%d", v+1)
		text = fmt.Sprintf("你在%s把成品第 %d 版交回产品成员：研发说它超出了已批准的第 %d 版设计。产品成员出设计第 %d 版，仍由你审核，研发不会继续。",
			channelNames[d.Channel], round, design, v+1)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	now := env.now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,screen,answers,at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		w.ID, d.Step, d.Kind, d.Channel, d.Request, sha, d.Text, "", answers, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			t, _, err := productDecided(ctx, db, d.Step, round, latest)
			return Decided{Text: t, Latest: latest}, err
		}
		return Decided{}, err
	}
	for _, m := range drafts {
		if _, err := tx.ExecContext(ctx, "UPDATE team_mark SET sent=1 WHERE id=? AND sent=0", m.ID); err != nil {
			return Decided{}, err
		}
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state='review',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='pending'", now, w.ID)
	if err != nil {
		return Decided{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Decided{}, Conflict
	}
	snapNext, _ := json.Marshal(next)
	res, err := tx.ExecContext(ctx, `INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'waiting_start')`,
		w.ID, stepKind, next.ID, string(snapNext), stepRound, stepInput)
	if err != nil {
		return Decided{}, err
	}
	step, _ := res.LastInsertId()
	if err := newAttempt(ctx, tx, w.ID, step, now); err != nil {
		return Decided{}, err
	}
	ev := map[string]string{"approve": "passed", "revise": "feedback", "redesign": "redesign"}[d.Kind]
	if err := event(ctx, tx, w.ID, d.Step, 0, ev, d.Request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	prepare(ctx, db, env, w.ID)
	if d.Kind == "revise" {
		latest = round + 1
	}
	return Decided{Done: true, Text: text, Latest: latest}, nil
}

// soloPass is the owner passing a version of a need done alone (一个人干):
// there is no tester, so the decision only records that the owner looked
// at this version (its digest locked); the need stays on the develop step
// and its assessment is computed from the developer's self-test (Assess).
// A version whose self-test failed is not passed. With 发布前要我看 off,
// AutoRelease merges it by itself, as after a test loop.
func soloPass(ctx context.Context, db *sql.DB, env Env, w *Work, d Decide, round int, cur *Product) (Decided, error) {
	for _, c := range cur.Tested {
		if c.Result == Failed {
			return Decided{}, Invalid("研发自测里有失败的检查项（" + c.Item + "）。这件事没有单独验收，自测失败的一版不能合进 main：请反馈修改，让研发修好再交。")
		}
	}
	text := fmt.Sprintf("你在%s看过了成品第 %d 版（摘要 %s），同意按「一个人干」合进 main。没有单独验收，研发自测就是证据；合进 main 仍按团队的发布开关来。",
		channelNames[d.Channel], round, short(cur.Digest))
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	now := env.now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,screen,answers,at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		w.ID, d.Step, "approve", d.Channel, d.Request, cur.Digest, "", "", "", now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			t, _, err := productDecided(ctx, db, d.Step, round, round)
			return Decided{Text: t, Latest: round}, err
		}
		return Decided{}, err
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='pending'", now, w.ID)
	if err != nil {
		return Decided{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Decided{}, Conflict
	}
	if err := event(ctx, tx, w.ID, d.Step, 0, "passed", d.Request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	if a, err := AutoRelease(ctx, db, env, w.ID); err != nil {
		return Decided{}, err
	} else if a.Text != "" {
		text += "\n" + a.Text
	}
	return Decided{Done: true, Text: text, Latest: round}, nil
}

// sameSession says why the tester cannot test in its session: it is the
// developer's (bound to the same session, or the session a develop
// dispatch of this need used). "" when it is another one.
func sameSession(ctx context.Context, q querier, task int64, qa, dev Member) string {
	if qa.ID == dev.ID {
		return "质量成员和研发是同一位成员，不能自己测自己的成品。请在「成员与会话」里换一位质量成员。"
	}
	if qa.Session != "" && qa.Tool == dev.Tool && qa.Session == dev.Session {
		return "质量成员绑定的会话就是研发用的那个，测试要在独立会话里做。请在「成员与会话」里给质量成员换一个会话，或改成专属会话。"
	}
	if qa.Session == "" {
		return ""
	}
	var n int
	_ = q.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id JOIN team_step s ON s.id=a.step_id
 WHERE r.task_id=? AND s.kind='develop' AND r.tool=? AND r.session_id=?`, task, qa.Tool, qa.Session).Scan(&n)
	if n > 0 {
		return "质量成员绑定的会话研发在这个需求里用过，测试要在独立会话里做。请在「成员与会话」里给质量成员换一个会话，或改成专属会话。"
	}
	return ""
}

// productDecided says how a product version was decided on before, ok
// false when it was not.
func productDecided(ctx context.Context, db *sql.DB, step int64, round, latest int) (string, bool, error) {
	var kind, channel string
	var at int64
	err := db.QueryRowContext(ctx, "SELECT kind,channel,at FROM team_decision WHERE step_id=?", step).Scan(&kind, &channel, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	word := map[string]string{"approve": "通过了体验", "revise": "提出了修改", "redesign": "交回了产品"}[kind]
	t := fmt.Sprintf("成品第 %d 版已经在%s%s（%s），这次没有再做。", round, channelNames[channel], word, time.UnixMilli(at).Format("01-02 15:04"))
	switch {
	case kind == "approve":
		t += "只按那次通过往下走一次。"
	case latest > round:
		t += fmt.Sprintf("请看第 %d 版。", latest)
	}
	return t, true, nil
}

// productOfTest is the product version a test step tests, with its copy
// (relative to the handoff folder) as recorded.
func productOfTest(ctx context.Context, q querier, w *Work) (n int, sum, copy string, err error) {
	n, sum = testOf(w.Step)
	err = q.QueryRowContext(ctx, `SELECT p.copy FROM team_product p JOIN team_step s ON s.id=p.step_id WHERE p.task_id=? AND s.kind='develop' AND p.n=? AND p.digest=?`, w.ID, n, sum).Scan(&copy)
	if errors.Is(err, sql.ErrNoRows) {
		return n, sum, "", Invalid(fmt.Sprintf("找不到通过体验的成品第 %d 版。", n))
	}
	return n, sum, copy, err
}

// testCopy makes sure the test step has its copy of the version: the
// developer's copy, still as delivered, copied into the test step's
// folder. The developer's copy and the project's HEAD stay as they are.
func testCopy(ctx context.Context, env Env, q querier, w *Work) (string, error) {
	n, sum, devCopy, err := productOfTest(ctx, q, w)
	if err != nil {
		return "", err
	}
	if _, now, ok := changesOf(env.Handoff, devCopy); !ok || now != sum {
		return "", Invalid(fmt.Sprintf("成品第 %d 版的研发副本在通过体验后改过或不见了，送测内容和你体验的不一样了。本次没有交给测试；请让研发重新交一版。", n))
	}
	mark := "product:" + sum
	if rel, ok := copyAt(env.Handoff, copyNames(w), mark); ok {
		return rel, nil
	}
	rel, err := cloneAt(ctx, env, devCopy, copyNames(w), mark, needDir(w))
	if err != nil {
		return "", err
	}
	if _, got, ok := changesOf(env.Handoff, rel); !ok || got != sum {
		return "", Invalid(fmt.Sprintf("复制出的测试副本和成品第 %d 版对不上，本次没有交给测试。", n))
	}
	return rel, nil
}

// Resend is one attachment of a product version sent to the phone: only
// that version's original file, after checking again that it may be
// shared (one the version delivered, unchanged since, a picture or a
// recording, small enough for the channel). Send does the sending (no
// AI). A repeated tap, or a file already sent, sends nothing more.
type Resend struct {
	Task    int64
	Version int
	Path    string
	Request string
	Send    func(name string, data []byte, kind string) error
	// Limit is the channel's limit for a file of this media type (0 or
	// nil: MaxPhoneFile only).
	Limit func(kind string) int64
	// Refuse says why the channel must not get this file ("": it may):
	// a media type it cannot carry, a name like a credential file's.
	Refuse func(name, kind string) string
	// Initial: the push with the product card, not the owner's 补发: a
	// file already tried is not tried again.
	Initial bool
}

// What became of one file (FileSent.State).
const (
	FileSent   = "sent"
	FileFailed = "failed" // the channel did not take it: 补发 may try again
	FileLocal  = "local"  // not to be sent (type, size, changed): seen on the Mac
	FileSkip   = "skip"   // already sent or being sent: nothing done
)

// FileResult is what became of one file: the state, the owner's text,
// and for a failure the channel's reason.
type FileResult struct {
	State  string
	Text   string
	Reason string
	Local  string
}

// ResendFile sends one attachment of a product version again. It says
// what happened; Local is where to look at the file on this Mac when it is
// not sent.
func ResendFile(ctx context.Context, db *sql.DB, env Env, r Resend) (text, local string, err error) {
	f, err := SendProductFile(ctx, db, env, r)
	return f.Text, f.Local, err
}

// staleSend is how long a send without an answer (AgentRelay stopped in
// between) holds the file: after it the owner's 补发 may send it again.
const staleSend = 5 * time.Minute

// SendProductFile sends one attachment of a product version to the phone
// (with the product card, or the owner's 补发), checking it again first.
func SendProductFile(ctx context.Context, db *sql.DB, env Env, r Resend) (FileResult, error) {
	if !requestRE.MatchString(r.Request) {
		return FileResult{}, Invalid("请求无效，请刷新页面后重试。")
	}
	w, err := load(ctx, db, r.Task)
	if err != nil {
		return FileResult{}, err
	}
	if w.SourceKind != "need" {
		return FileResult{}, Invalid("这个任务没有成品附件。")
	}
	if err := env.Folder(); err != nil {
		return FileResult{}, err
	}
	var step int64
	var digest string
	err = db.QueryRowContext(ctx, `SELECT s.id,p.digest FROM team_step s JOIN team_product p ON p.step_id=s.id WHERE s.task_id=? AND s.kind='develop' AND s.round=?`, w.ID, r.Version).Scan(&step, &digest)
	if errors.Is(err, sql.ErrNoRows) || err == nil && digest == "" {
		return FileResult{State: FileLocal, Text: fmt.Sprintf("找不到成品第 %d 版，没有发送。", r.Version)}, nil
	}
	if err != nil {
		return FileResult{}, err
	}
	rel := filepath.Clean(r.Path)
	local := filepath.Join(env.Handoff, rel)
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里看"
	refuse := func(text string) (FileResult, error) {
		return FileResult{State: FileLocal, Text: text, Local: local}, nil
	}
	var sum string
	err = db.QueryRowContext(ctx, "SELECT sha256 FROM team_screen WHERE step_id=? AND path=?", step, rel).Scan(&sum)
	if errors.Is(err, sql.ErrNoRows) {
		return FileResult{State: FileLocal, Text: fmt.Sprintf("这个文件不是成品第 %d 版交付的附件，不能发送。", r.Version)}, nil
	}
	if err != nil {
		return FileResult{}, err
	}
	kind := MediaType(rel)
	if kind == "" || kind == "image/svg+xml" {
		return refuse("「" + filepath.Base(rel) + "」的类型不能发到手机（SVG 等可能带脚本）。" + where + "。")
	}
	if r.Refuse != nil {
		if why := r.Refuse(filepath.Base(rel), kind); why != "" {
			return refuse("「" + filepath.Base(rel) + "」" + why + "，没有发送。" + where + "。")
		}
	}
	limit := int64(MaxPhoneFile)
	if r.Limit != nil {
		if l := r.Limit(kind); l > 0 && l < limit {
			limit = l
		}
	}
	got, size, serr := streamSum(env.Handoff, rel, MaxMedia)
	switch {
	case serr != nil && !errors.Is(serr, errTooLarge):
		return FileResult{State: FileLocal, Text: "「" + filepath.Base(rel) + "」的原件不见了，没有发送。" + where + "。"}, nil
	case serr == nil && got != sum:
		return refuse("「" + filepath.Base(rel) + "」在交付后改过，和成品第 " + strconv.Itoa(r.Version) + " 版对不上，没有发送。" + where + "。")
	case errors.Is(serr, errTooLarge) || size > limit:
		return refuse(fmt.Sprintf("「%s」有 %.1f MB，超过手机渠道的上限，没有发送。", filepath.Base(rel), float64(size)/(1<<20)) + where + "。")
	}
	// Claim it: once per version and file. The first push never sends a
	// file tried before; a 补发 may send a failed one again, or one whose
	// send got no answer for a while (AgentRelay stopped in between).
	now := env.now()
	q := `INSERT INTO team_resend(task_id,step_id,path,sha256,request,state,at) VALUES(?,?,?,?,?,'sending',?)
 ON CONFLICT(step_id,path) DO UPDATE SET state='sending',request=excluded.request,reason='',at=excluded.at
 WHERE team_resend.state IN ('failed','local') OR (team_resend.state='sending' AND team_resend.at<?)`
	if r.Initial {
		q = `INSERT INTO team_resend(task_id,step_id,path,sha256,request,state,at) VALUES(?,?,?,?,?,'sending',?) ON CONFLICT(step_id,path) DO NOTHING`
	}
	args := []any{w.ID, step, rel, sum, r.Request, now}
	if !r.Initial {
		args = append(args, now-staleSend.Milliseconds())
	}
	res, err := db.ExecContext(ctx, q, args...)
	if err != nil {
		return FileResult{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		var state string
		var at int64
		_ = db.QueryRowContext(ctx, "SELECT state,at FROM team_resend WHERE step_id=? AND path=?", step, rel).Scan(&state, &at)
		if state == "sending" {
			// Sent, or stopped in between: not told apart, so not claimed
			// to have arrived (Reason "sending").
			return FileResult{State: FileSkip, Reason: "sending", Text: "「" + filepath.Base(rel) + "」正在发送，或上次发送中途中断、没有确认送达，这次没有再发。" + where + "。"}, nil
		}
		if state == "failed" {
			var reason string
			_ = db.QueryRowContext(ctx, "SELECT reason FROM team_resend WHERE step_id=? AND path=?", step, rel).Scan(&reason)
			return FileResult{State: FileFailed, Reason: reason, Local: local, Text: "「" + filepath.Base(rel) + "」上次没有送达，可以点「重新发送原件」。"}, nil
		}
		return FileResult{State: FileSkip, Text: fmt.Sprintf("成品第 %d 版的「%s」已经发到手机了（%s），这次没有再发。", r.Version, filepath.Base(rel), time.UnixMilli(at).Format("01-02 15:04"))}, nil
	}
	f, err := os.OpenFile(local, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	var data []byte
	if err == nil {
		data, err = io.ReadAll(io.LimitReader(f, MaxPhoneFile+1))
		f.Close()
	}
	if err == nil && digest256(data) != sum {
		err = errors.New("原件和交付时对不上")
	}
	state, reason := "sent", ""
	if err == nil && r.Send != nil {
		err = r.Send(filepath.Base(rel), data, kind)
	} else if r.Send == nil {
		err = errors.New("这个渠道发不了文件")
	}
	if err != nil {
		state, reason = "failed", failReason(err, env.Handoff)
	}
	if _, uerr := db.ExecContext(ctx, "UPDATE team_resend SET state=?,reason=?,at=? WHERE step_id=? AND path=? AND state='sending'", state, reason, env.now(), step, rel); uerr != nil {
		return FileResult{}, uerr
	}
	verb := "补发"
	if r.Initial {
		verb = "发到手机"
	}
	tx, err2 := db.BeginTx(ctx, nil)
	if err2 == nil {
		t := fmt.Sprintf("%s：成品第 %d 版的原件「%s」（SHA-256 %s），没有调用 AI。", verb, r.Version, filepath.Base(rel), short(sum))
		if state == "failed" {
			t = fmt.Sprintf("%s成品第 %d 版的「%s」没有成功：%s。可以在手机上点「重新发送原件」，或在电脑上查看。", verb, r.Version, filepath.Base(rel), reason)
		}
		_ = event(ctx, tx, w.ID, step, 0, "resend", "", t, env.now())
		_ = tx.Commit()
	}
	if state == "failed" {
		return FileResult{State: FileFailed, Reason: reason, Local: local, Text: verb + "「" + filepath.Base(rel) + "」没有成功：" + reason + "。可以再点一次「重新发送原件」，或" + where + "。"}, nil
	}
	return FileResult{State: FileSent, Text: fmt.Sprintf("已%s成品第 %d 版的原件「%s」，摘要和交付时一致。只发原文件，没有调用 AI，不耗模型额度。", map[bool]string{true: "发出", false: "补发"}[r.Initial], r.Version, filepath.Base(rel))}, nil
}

func digest256(b []byte) string { return digest(b) }

// failReason is why a send did not arrive, as the phone's cards and the
// events may say it: the channel's own words, without this Mac's folder
// (a path of the Mac never goes to the phone) and without anything that
// looks like a secret.
func failReason(err error, handoff string) string {
	s := err.Error()
	if handoff != "" {
		s = strings.ReplaceAll(s, handoff, "…")
	}
	if home, herr := os.UserHomeDir(); herr == nil && len(home) > 1 {
		s = strings.ReplaceAll(s, home, "~")
	}
	return clipRunes(redact.Screen(s), 200)
}

// feedbackSource writes the owner's feedback on product version from into
// the next develop step's source: the pictures (path and SHA-256 as
// delivered), each mark's place as fractions of the picture and the
// words. Nothing else of any conversation goes with it. unfinished is a
// version the developer did not finish: it has no digest and this round's
// copy is exported again from the design's commit, not copied from it.
func feedbackSource(ctx context.Context, q querier, w *Work, handoff string, from int, unfinished bool, p func(string, ...any)) error {
	var step int64
	var digest string
	err := q.QueryRowContext(ctx, `SELECT s.id,COALESCE(t.digest,'') FROM team_step s LEFT JOIN team_product t ON t.step_id=s.id WHERE s.task_id=? AND s.kind='develop' AND s.round=?`, w.ID, from).Scan(&step, &digest)
	if err != nil {
		return err
	}
	dec, err := decisionOf(ctx, q, step)
	if err != nil {
		return err
	}
	marks, err := marksOf(ctx, q, step)
	if err != nil {
		return err
	}
	var report string
	_ = q.QueryRowContext(ctx, "SELECT path FROM team_artifact WHERE step_id=? AND kind='report' AND late=0 ORDER BY id DESC LIMIT 1", step).Scan(&report)
	p("")
	if unfinished {
		p("## 上一版（成品第 %d 版）没做完", from)
		p("")
		p("- 上一版的交付说明：%s。先读它的「还没做的」，这一轮接着把没做的做完。", filepath.Join(handoff, report))
		p("- 这次的独立副本是从设计的提交重新导出的，不含上一版的改动。上一版的副本在 %s 下面，先把它的改动搬过来、核对一致，再接着做；交付说明里写明搬了什么。", filepath.Dir(filepath.Join(handoff, report)))
	} else {
		p("## 用户对成品第 %d 版的反馈", from)
		p("")
		p("- 上一版（成品第 %d 版，摘要 %s）的交付说明：%s", from, short(digest), filepath.Join(handoff, report))
		p("- 这次的独立副本是从成品第 %d 版的副本复制的，接着它改，不用从头做。", from)
	}
	p("- 标注坐标按原图比例：0 是左边或上边，1 是右边或下边；box 是框选的两个对角，arrow 从 (x1,y1) 指向 (x2,y2)。")
	n := 0
	for _, m := range marks {
		if !m.Sent {
			continue
		}
		n++
		p("")
		p("### 反馈 %d · %s", n, filepath.Base(m.Path))
		p("")
		p("- 原图：%s（SHA-256 %s）", filepath.Join(handoff, m.Path), m.SHA)
		for _, s := range m.Shapes {
			word := map[string]string{"box": "框选", "arrow": "箭头"}[s.Kind]
			p("- %s：(%.4f, %.4f) → (%.4f, %.4f)", word, s.X1, s.Y1, s.X2, s.Y2)
		}
		if m.Text != "" {
			p("- 要改什么：%s", oneLine(m.Text))
		}
	}
	if dec != nil && dec.Text != "" {
		p("")
		p("用户的整体意见：")
		p("")
		for _, l := range strings.Split(dec.Text, "\n") {
			p("> %s", strings.TrimRight(l, " \t"))
		}
	}
	return nil
}

// testSource writes a test step's source: first the acceptance basis (the
// approved design's checks, to make the checklist from), then the
// developer's self-test, with what was not run kept as not run.
func testSource(ctx context.Context, q querier, w *Work, handoff string, designs []Design, p func(string, ...any)) error {
	n, sum, _, err := productOfTest(ctx, q, w)
	if err != nil {
		return err
	}
	products, err := productsOf(ctx, q, w, handoff)
	if err != nil {
		return err
	}
	var pr *Product
	for i := range products {
		if products[i].N == n && products[i].Digest == sum {
			pr = &products[i]
		}
	}
	if pr == nil {
		return Invalid(fmt.Sprintf("找不到通过体验的成品第 %d 版。", n))
	}
	approved := noDesign(w, pr.Design)
	for i := range designs {
		if approved == nil && designs[i].Version == pr.Design && designs[i].Decision != nil && designs[i].Decision.Kind == "approve" {
			approved = &designs[i]
		}
	}
	if approved == nil {
		return Invalid(fmt.Sprintf("找不到批准的第 %d 版设计。", pr.Design))
	}
	var channel string
	var at int64
	_ = q.QueryRowContext(ctx, "SELECT channel,at FROM team_decision WHERE step_id=? AND kind='approve'", pr.Step).Scan(&channel, &at)
	p("# 测试交接 · %s · 成品第 %d 版", w.Title, n)
	p("")
	p("> AgentRelay 根据用户通过体验的成品生成。先按验收依据列检查清单，再看研发自测；需求讨论和其他会话记录不在这里。")
	p("")
	p("- 送测版本：成品第 %d 版（内容摘要 %s）：用户实际体验过的研发副本，不是项目当前的 HEAD", n, sum)
	p("- 用户在%s通过体验：%s", channelNames[channel], time.UnixMilli(at).Format("2006-01-02 15:04"))
	if approved.Version == 0 {
		p("- 这件事按「%s」走，没有设计稿：验收依据是用户的话", NeedFlowNames[w.NeedFlow])
	} else {
		p("- 批准的设计：第 %d 版（%s，SHA-256 %s）", approved.Version, approved.Path, short(approved.SHA))
	}
	p("")
	p("## 一、验收依据（先读，据此写检查清单）")
	p("")
	for _, c := range approved.Checks {
		p("- %s", c)
	}
	if len(approved.Points) > 0 {
		p("")
		p("### 方案要点")
		p("")
		for _, c := range approved.Points {
			p("- %s", c)
		}
	}
	if len(approved.Screens) > 0 {
		p("")
		p("### 静态设计稿")
		p("")
		for _, s := range approved.Screens {
			p("- %s %s：%s（SHA-256 %s）", s.N, s.Name, filepath.Join(handoff, s.File), short(s.SHA))
		}
	}
	p("")
	p("## 二、研发自测（检查清单写好后再读）")
	p("")
	p("- 研发交付说明：%s", pr.Path)
	for _, c := range pr.Tested {
		p("- 研发%s：%s", ResultNames[c.Result], c.Item)
	}
	for _, c := range pr.Untested {
		p("- 尚未实测（研发写的是「%s」）：%s", ResultNames[c.Result], c.Item)
	}
	p("")
	p("研发没有实测的项，你实测了才能写「实测通过」；做不到的保持「未验证」，写明缺什么。")
	p("")
	p("## 范围")
	p("")
	p("- 只测成品第 %d 版：在测试副本里读代码、跑命令，不改研发副本和项目工作区。", n)
	p("- 体验通过不等于质量通过；你的结论只供用户核对，不授权合并、发布、上线或放宽权限。")
	return nil
}

// throughLink reports whether rel (inside root) is a link or lies under
// one: such a file is never read as a delivered one.
func throughLink(root, rel string) bool {
	cur := root
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

var (
	topBulletRE = regexp.MustCompile(`^(?:[-*+•·]|\d{1,2}[.、)）])\s+`)
	emphasisRE  = regexp.MustCompile("\\*\\*|__|`")
)

// summaryItem reads one line of a 改动摘要 section as one point: a top-level
// list item (or a plain line), never a nested one (indented), without
// Markdown emphasis or code marks, and without a trailing colon that only
// introduced the nested items. ok is false for what is not a point.
func summaryItem(raw string) (string, bool) {
	raw = strings.ReplaceAll(raw, "\t", "    ")
	if strings.TrimSpace(raw) == "" || strings.HasPrefix(strings.TrimSpace(raw), "|") {
		return "", false
	}
	if len(raw)-len(strings.TrimLeft(raw, " ")) >= 2 {
		return "", false // nested
	}
	t := strings.TrimSpace(raw)
	t = topBulletRE.ReplaceAllString(t, "")
	t = emphasisRE.ReplaceAllString(t, "")
	t = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(t), "：:"))
	if t == "" {
		return "", false
	}
	return clipRunes(t, 300), true
}
