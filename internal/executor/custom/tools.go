package custom

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/proc"
)

// ExecutorName is policy.Action.Executor for custom models.
const ExecutorName = "custom"

// Limits of what one tool result carries (design 「经济模式」: 单个工具结果
// 超长时截断，并告诉模型去哪看全文).
const (
	maxResult   = 30000 // characters
	readLines   = 2000
	maxFound    = 500
	maxMatches  = 200
	searchBytes = 2 << 20
)

func decl(name, desc, params string) custommodel.Tool {
	return custommodel.Tool{Type: "function", Function: custommodel.FunctionDecl{Name: name, Description: desc, Parameters: json.RawMessage(params)}}
}

// toolDecls are the tools the model gets: files and commands.
func toolDecls() []custommodel.Tool {
	return []custommodel.Tool{
		decl("read_file", "Read a text file. Lines are numbered from 1; use offset and limit to read part of a long file.",
			`{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"integer","description":"first line, from 1"},"limit":{"type":"integer"}},"required":["path"],"additionalProperties":false}`),
		decl("list_dir", "List a directory.",
			`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`),
		decl("find_files", "Find files whose name matches a glob pattern such as *.go, under a directory.",
			`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"}},"required":["pattern"],"additionalProperties":false}`),
		decl("search", "Search file contents for a regular expression (RE2) under a directory.",
			`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"}},"required":["pattern"],"additionalProperties":false}`),
		decl("write_file", "Create or overwrite a file with the whole content.",
			`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"],"additionalProperties":false}`),
		decl("replace", "Replace one exact piece of text in a file. old must occur exactly once.",
			`{"type":"object","properties":{"path":{"type":"string"},"old":{"type":"string"},"new":{"type":"string"}},"required":["path","old","new"],"additionalProperties":false}`),
		decl("fetch_url", "Read a web page (http or https) as text. The owner may be asked first.",
			`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"],"additionalProperties":false}`),
		decl("run_command", "Run a shell command (/bin/sh -c) in the working directory and return its output and exit code.",
			`{"type":"object","properties":{"command":{"type":"string"},"timeout_seconds":{"type":"integer"}},"required":["command"],"additionalProperties":false}`),
	}
}

type toolArgs struct {
	Path    string `json:"path"`
	Offset  int    `json:"offset"`
	Limit   int    `json:"limit"`
	Pattern string `json:"pattern"`
	Content string `json:"content"`
	Old     string `json:"old"`
	New     string `json:"new"`
	Command string `json:"command"`
	URL     string `json:"url"`
	Timeout int    `json:"timeout_seconds"`
}

// required are each tool's keys; any other key is refused, so a field the
// tool does not know never carries a path past Policy.
var required = map[string][]string{
	"read_file": {"path"}, "list_dir": {"path"}, "find_files": {"pattern"}, "search": {"pattern"},
	"write_file": {"path", "content"}, "replace": {"path", "old", "new"}, "run_command": {"command"},
	"fetch_url": {"url"},
}

var allowed = map[string][]string{
	"read_file": {"path", "offset", "limit"}, "list_dir": {"path"}, "find_files": {"pattern", "path"},
	"search": {"pattern", "path"}, "write_file": {"path", "content"}, "replace": {"path", "old", "new"},
	"run_command": {"command", "timeout_seconds"},
	"fetch_url":   {"url"},
}

// parseArgs checks a call's arguments; the error is told to the model.
func parseArgs(name, raw string) (toolArgs, error) {
	var a toolArgs
	keys, ok := allowed[name]
	if !ok {
		return a, fmt.Errorf("没有叫 %q 的工具", name)
	}
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return a, fmt.Errorf("参数不是一个合法的 JSON 对象（%v）", err)
	}
	ok2 := map[string]bool{}
	for _, k := range keys {
		ok2[k] = true
	}
	for k := range fields {
		if !ok2[k] {
			return a, fmt.Errorf("参数 %q 这个工具不认", k)
		}
	}
	for _, k := range required[name] {
		if _, ok := fields[k]; !ok {
			return a, fmt.Errorf("缺参数 %q", k)
		}
	}
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return a, fmt.Errorf("参数类型不对（%v）", err)
	}
	return a, nil
}

func (r *run) abs(p string) string {
	if p == "" {
		p = "."
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.req.Workspace, p)
	}
	return filepath.Clean(p)
}

func fingerprint(tool, input, cwd string) string {
	h := sha256.Sum256([]byte(tool + "\x00" + input + "\x00" + cwd))
	return hex.EncodeToString(h[:])
}

// action is what Policy grades for a call.
func (r *run) action(name string, a toolArgs, raw, callID string) executor.ActionRequest {
	act := policy.Action{Executor: ExecutorName, Cwd: r.req.Workspace, RawTool: name}
	req := executor.ActionRequest{Fingerprint: fingerprint(name, raw, r.req.Workspace), ItemID: callID}
	switch name {
	case "fetch_url":
		// Reading a web page goes to Policy as a tool of its own (design
		// 「联网」: 读网页经过判定才执行).
		act.Kind, act.RawTool = policy.KindTool, "fetch_url "+a.URL
	case "run_command":
		act.Kind, act.Command = policy.KindCommand, a.Command
	case "write_file", "replace":
		p := r.abs(a.Path)
		act.Kind, act.Paths = policy.KindWrite, []string{p}
		change := executor.ChangeModified
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			change = executor.ChangeAdded
		}
		req.Changes = []executor.FileChange{{Path: p, Change: change}}
	default:
		act.Kind, act.Paths = policy.KindRead, []string{r.abs(a.Path)}
	}
	req.Action = act
	return req
}

func stepText(name string, a toolArgs) string {
	short := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if utf8.RuneCountInString(s) > 60 {
			s = string([]rune(s)[:60]) + "…"
		}
		return s
	}
	switch name {
	case "read_file":
		return "在读 " + short(a.Path)
	case "list_dir":
		return "在看 " + short(a.Path)
	case "find_files":
		return "在找 " + short(a.Pattern)
	case "search":
		return "在搜索：" + short(a.Pattern)
	case "write_file", "replace":
		return "在改 " + short(a.Path)
	case "fetch_url":
		return "在读网页 " + short(a.URL)
	}
	return "在跑 " + short(a.Command)
}

// tool runs one call after Policy judged it and returns what the model is
// told; cancelled when the task is being stopped.
func (r *run) tool(ctx context.Context, tc custommodel.ToolCall) (string, bool) {
	name := tc.Function.Name
	if r.mcp != nil && r.mcp.byTool[name] != nil {
		// An MCP tool: judged as a tool of its own, then run by its server.
		r.cb.OnStep(executor.Step{Text: "在用 " + strings.TrimPrefix(name, "mcp__")})
		act := policy.Action{Executor: ExecutorName, Kind: policy.KindTool, Cwd: r.req.Workspace, RawTool: name}
		j := r.cb.OnJudge(ctx, executor.ActionRequest{Action: act, Fingerprint: fingerprint(name, tc.Function.Arguments, r.req.Workspace), ItemID: tc.ID})
		switch j.Verdict {
		case executor.Cancel:
			return "没执行：任务被停下。", true
		case executor.Decline:
			if j.Message == "" {
				j.Message = "这一步不能做。"
			}
			return "没执行：" + j.Message, false
		}
		return r.mcp.callTool(ctx, name, tc.Function.Arguments), ctx.Err() != nil
	}
	a, err := parseArgs(name, tc.Function.Arguments)
	if err != nil {
		return "没执行：" + err.Error() + "。按工具说明重新调用。", false
	}
	if name == "run_command" && sandboxed(r.req) && !sandboxAvailable() {
		// Never unsandboxed in 严格模式.
		return "没执行：这台 Mac 上找不到 macOS 的沙箱程序（" + SandboxExec + "），严格模式下不能跑命令。", false
	}
	r.cb.OnStep(executor.Step{Text: stepText(name, a)})
	j := r.cb.OnJudge(ctx, r.action(name, a, tc.Function.Arguments, tc.ID))
	switch j.Verdict {
	case executor.Cancel:
		return "没执行：任务被停下。", true
	case executor.Decline:
		msg := j.Message
		if msg == "" {
			msg = "这一步不能做。"
		}
		return "没执行：" + msg, false
	}
	switch name {
	case "read_file":
		return r.readFile(a), false
	case "list_dir":
		return listDir(r.abs(a.Path)), false
	case "find_files":
		return findFiles(ctx, r.abs(a.Path), a.Pattern), false
	case "search":
		return search(ctx, r.abs(a.Path), a.Pattern), false
	case "write_file":
		return writeFile(r.abs(a.Path), a.Content), false
	case "replace":
		return replaceText(r.abs(a.Path), a.Old, a.New), false
	case "fetch_url":
		return r.fetch(ctx, a.URL), false
	}
	return r.command(ctx, a), ctx.Err() != nil
}

func (r *run) readFile(a toolArgs) string {
	p := r.abs(a.Path)
	f, err := os.Open(p)
	if err != nil {
		return "读不了：" + err.Error()
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.IsDir() {
		return "这是一个文件夹，用 list_dir 看。"
	}
	if text, ok, err := documentText(p); ok {
		// PDF, Word and RTF: the text, extracted on this Mac (design 「附件」).
		if err != nil {
			return "这个文件的文字取不出来：" + err.Error()
		}
		if len(text) > maxResult {
			text = text[:maxResult] + "\n…（太长，后面省略）"
		}
		return text
	}
	head := make([]byte, 512)
	n, _ := f.Read(head)
	if typ := http.DetectContentType(head[:n]); n > 0 && strings.HasPrefix(typ, "image/") {
		return "这是一张图片（" + typ + "）：" + p
	}
	if bytes.IndexByte(head[:n], 0) >= 0 {
		return "这是二进制文件，不能按文字读：" + p
	}
	_, _ = f.Seek(0, 0)
	from := a.Offset
	if from < 1 {
		from = 1
	}
	limit := a.Limit
	if limit <= 0 || limit > readLines {
		limit = readLines
	}
	var b strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	line, shown := 0, 0
	for sc.Scan() {
		line++
		if line < from {
			continue
		}
		if shown >= limit || b.Len() > maxResult {
			return b.String() + fmt.Sprintf("\n…（后面还有，从第 %d 行接着读：offset=%d）", line, line)
		}
		fmt.Fprintf(&b, "%d\t%s\n", line, sc.Text())
		shown++
	}
	if err := sc.Err(); err != nil {
		return b.String() + "\n读到一半出错：" + err.Error()
	}
	if shown == 0 {
		return fmt.Sprintf("（文件只有 %d 行）", line)
	}
	return b.String()
}

func listDir(p string) string {
	es, err := os.ReadDir(p)
	if err != nil {
		return "看不了：" + err.Error()
	}
	var b strings.Builder
	for i, e := range es {
		if i >= maxFound {
			fmt.Fprintf(&b, "…（一共 %d 项，只列了前 %d 项）\n", len(es), maxFound)
			break
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		b.WriteString(name + "\n")
	}
	if b.Len() == 0 {
		return "（空文件夹）"
	}
	return b.String()
}

func skipDir(d fs.DirEntry) bool {
	n := d.Name()
	return d.IsDir() && (n == ".git" || n == "node_modules")
}

func findFiles(ctx context.Context, root, pattern string) string {
	if _, err := filepath.Match(pattern, ""); err != nil {
		return "模式写得不对：" + err.Error()
	}
	var found []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		if p != root && skipDir(d) {
			return filepath.SkipDir
		}
		if ok, _ := filepath.Match(pattern, d.Name()); ok {
			found = append(found, p)
		}
		if len(found) > maxFound {
			return fs.SkipAll
		}
		return nil
	})
	if len(found) == 0 {
		return "没找到。"
	}
	sort.Strings(found)
	note := ""
	if len(found) > maxFound {
		found, note = found[:maxFound], fmt.Sprintf("\n…（超过 %d 个，只列了前面的，把范围缩小些）", maxFound)
	}
	return strings.Join(found, "\n") + note
}

func search(ctx context.Context, root, pattern string) string {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "正则写得不对：" + err.Error()
	}
	var b strings.Builder
	hits := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil || hits >= maxMatches {
			return nil
		}
		if p != root && skipDir(d) {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() > searchBytes || !fi.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				if len(line) > 300 {
					line = line[:300] + "…"
				}
				fmt.Fprintf(&b, "%s:%d:%s\n", p, i+1, line)
				if hits++; hits >= maxMatches {
					fmt.Fprintf(&b, "…（超过 %d 处，只列了前面的，把范围缩小些）\n", maxMatches)
					break
				}
			}
		}
		return nil
	})
	if hits == 0 {
		return "没搜到。"
	}
	return b.String()
}

func writeFile(p, content string) string {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "写不了：" + err.Error()
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(p); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		return "写不了：" + err.Error()
	}
	return fmt.Sprintf("已写入 %s（%d 字节）", p, len(content))
}

func replaceText(p, old, repl string) string {
	data, err := os.ReadFile(p)
	if err != nil {
		return "读不了：" + err.Error()
	}
	if old == "" {
		return "old 不能是空的。"
	}
	switch n := strings.Count(string(data), old); n {
	case 0:
		return "没改：文件里找不到 old 这段原文。先 read_file 看一下现在的内容。"
	case 1:
	default:
		return fmt.Sprintf("没改：old 在文件里出现了 %d 次，多带几行上下文让它只出现一次。", n)
	}
	fi, _ := os.Stat(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(data), old, repl, 1)), fi.Mode().Perm()); err != nil {
		return "写不了：" + err.Error()
	}
	return "已替换 " + p + " 里的一段。"
}

func (r *run) commandTimeout(a toolArgs) time.Duration {
	d := r.e.CommandTimeout
	if d <= 0 {
		d = 10 * time.Minute
	}
	if a.Timeout > 0 && time.Duration(a.Timeout)*time.Second < d {
		d = time.Duration(a.Timeout) * time.Second
	}
	return d
}

// command runs a command in its own process group with the run's
// environment, which never holds the API key. Stopping the task stops the
// group.
func (r *run) command(ctx context.Context, a toolArgs) string {
	out, err := os.CreateTemp(r.req.Env.TmpDir, "agentrelay-cmd-*.log")
	if err != nil {
		return "跑不了：" + err.Error()
	}
	defer os.Remove(out.Name())
	defer out.Close()
	cmd := exec.Command("/bin/sh", "-c", a.Command)
	if sandboxed(r.req) {
		cmd = exec.Command(SandboxExec, "-p", SandboxProfile(r.req), "/bin/sh", "-c", a.Command)
	}
	cmd.Dir = r.req.Workspace
	cmd.Env = r.req.CustomEnv()
	cmd.Stdout, cmd.Stderr = out, out
	g, err := proc.Start(cmd)
	if err != nil {
		return "跑不了：" + err.Error()
	}
	timer := time.NewTimer(r.commandTimeout(a))
	defer timer.Stop()
	note := ""
	select {
	case <-g.Exited():
		g.Wait()
	case <-ctx.Done():
		g.Stop(proc.Grace)
		return "没跑完：任务被停下。"
	case <-timer.C:
		g.Stop(proc.Grace)
		note = "\n（超时，已停下）"
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	data, _ := os.ReadFile(out.Name())
	text := string(data)
	if len(text) > maxResult {
		full := ""
		if f, err := os.CreateTemp(r.req.Env.TmpDir, "agentrelay-output-*.txt"); err == nil {
			_, _ = f.Write(data)
			f.Close()
			full = "，完整输出在 " + f.Name() + "，用 read_file 分段读"
		}
		text = text[:maxResult/2] + "\n…（中间省略" + full + "）…\n" + text[len(text)-maxResult/2:]
	}
	return fmt.Sprintf("退出码 %d%s\n%s", code, note, text)
}

// documentText extracts a document's text: PDF with PDFKit (osascript),
// docx, doc, rtf and odt with textutil. ok is false for other files.
func documentText(path string) (string, bool, error) {
	ext := strings.ToLower(filepath.Ext(path))
	var cmd *exec.Cmd
	switch ext {
	case ".pdf":
		js := `ObjC.import("PDFKit"); function run(a){ const d = $.PDFDocument.alloc.initWithURL($.NSURL.fileURLWithPath(a[0])); if (!d || d.isNil()) throw "not a PDF"; const s = d.string; return s.isNil() ? "" : s.js }`
		cmd = exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", js, path)
	case ".docx", ".doc", ".rtf", ".odt":
		cmd = exec.Command("/usr/bin/textutil", "-convert", "txt", "-stdout", path)
	default:
		return "", false, nil
	}
	out, err := cmd.Output()
	if err != nil {
		return "", true, errors.New("文件可能损坏或加密了")
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "（这个文件里没有能取出的文字，可能是扫描件）", true, nil
	}
	return text, true, nil
}

var (
	scriptRE = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	tagRE    = regexp.MustCompile(`(?s)<[^>]+>`)
	blankRE  = regexp.MustCompile(`\n\s*\n+`)
)

// fetch reads a web page through AgentRelay's proxy settings (Executor.HTTP)
// and returns its text; HTML is reduced to its words.
func (r *run) fetch(ctx context.Context, raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "地址不对：只能读 http 或 https 的网页。"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	req.Header.Set("User-Agent", "AgentRelay")
	hc := r.e.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "读不了这个网页：" + err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	text := string(b)
	if strings.Contains(resp.Header.Get("Content-Type"), "html") {
		text = scriptRE.ReplaceAllString(text, "")
		text = tagRE.ReplaceAllString(text, "\n")
		text = html.UnescapeString(text)
		text = blankRE.ReplaceAllString(strings.ReplaceAll(text, "\r", ""), "\n\n")
	}
	text = strings.TrimSpace(text)
	if !utf8.ValidString(text) {
		return fmt.Sprintf("HTTP %d，内容不是文字（%s）。", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if len(text) > maxResult {
		text = text[:maxResult]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		text += "\n…（太长，后面省略）"
	}
	return fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, text)
}
