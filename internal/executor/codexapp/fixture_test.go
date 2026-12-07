package codexapp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Fixtures are real app-server exchanges recorded from codex-cli 0.174.0
// (see verification/task-8-v4.md「夹具」) and sanitized by sanitize: local
// paths become placeholders, thread, turn, item and request IDs become
// synthetic ones, account and installation data are replaced or dropped.
// Lines are "C> <json>" (client to app-server), "S> <json>" (app-server to
// client), "# process <n>" between app-server processes and "# ..."
// comments.

// recLayout names the local paths of a recording; sanitize turns them into
// the placeholders of the same name.
type recLayout struct {
	Root      string `json:"root"`      // {{ROOT}}
	Workspace string `json:"workspace"` // {{WORKSPACE}}
	Data      string `json:"data"`      // {{DATA}}
	GitDir    string `json:"gitDir"`    // {{GITDIR}}
	Tmp       string `json:"tmp"`       // {{TMP}}
	Home      string `json:"home"`      // {{HOME}}
	CodexHome string `json:"codexHome"` // {{CODEX_HOME}}
}

func (l recLayout) pairs() [][2]string {
	var p [][2]string
	add := func(path, name string) {
		if path == "" {
			return
		}
		p = append(p, [2]string{path, "{{" + name + "}}"})
		if strings.HasPrefix(path, "/private/") {
			p = append(p, [2]string{strings.TrimPrefix(path, "/private"), "{{" + name + "}}"})
		}
	}
	add(l.Workspace, "WORKSPACE")
	add(l.GitDir, "GITDIR")
	add(l.Tmp, "TMP")
	add(l.Data, "DATA")
	add(l.CodexHome, "CODEX_HOME")
	add(l.Root, "ROOT")
	add(l.Home, "HOME")
	sort.SliceStable(p, func(i, j int) bool { return len(p[i][0]) > len(p[j][0]) })
	return p
}

// dropped notifications carry account or installation data and nothing the
// executor reads.
var dropped = map[string]bool{
	"account/rateLimits/updated":   true,
	"account/updated":              true,
	"remoteControl/status/changed": true,
}

var (
	reUUID   = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	reIDs    = regexp.MustCompile(`\b(msg|rs|call|req)_[0-9A-Za-z]{16,}`)
	reCFRay  = regexp.MustCompile(`cf-ray: [0-9a-f]+-[A-Z]+`)
	reEmail  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	reUserID = regexp.MustCompile(`\buser-[A-Za-z0-9]{12,}`)
)

// sanitize turns a raw recording into a fixture.
func sanitize(raw []byte, lay recLayout, extra [][2]string) ([]byte, error) {
	uuids := map[string]string{}
	ids := map[string]string{}
	methods := map[string]string{} // client request id -> method
	mcpNames := map[string]string{}
	var out bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 1<<20), MaxLine+16)
	pairs := append(lay.pairs(), extra...)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			out.WriteString(line + "\n")
			continue
		}
		if len(line) < 3 || (line[:3] != "C> " && line[:3] != "S> ") {
			return nil, fmt.Errorf("bad line %.40q", line)
		}
		dir, body := line[:3], line[3:]
		var m message
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			return nil, fmt.Errorf("bad json: %v", err)
		}
		switch {
		case dir == "S> " && dropped[m.Method]:
			continue
		case dir == "C> " && m.isRequest():
			methods[string(m.ID)] = m.Method
		case dir == "S> " && m.isResponse():
			switch methods[string(m.ID)] {
			case "account/read":
				if !bytes.Contains(m.Result, []byte(`"account":null`)) {
					body = fmt.Sprintf(`{"id":%s,"result":{"account":{"type":"chatgpt","email":"owner@example.invalid","planType":"plus","workspaceName":null},"userId":"user-synthetic","requiresOpenaiAuth":true,"workspaceRouting":null}}`, m.ID)
				}
			case "config/read":
				reduced, err := reduceConfigRead(m.Result, mcpNames)
				if err != nil {
					return nil, err
				}
				body = fmt.Sprintf(`{"id":%s,"result":%s}`, m.ID, reduced)
			case "initialize":
				var r map[string]any
				if json.Unmarshal(m.Result, &r) == nil {
					r["userAgent"] = "agentrelay/0.174.0 (Mac OS; arm64)"
					b, _ := json.Marshal(r)
					body = fmt.Sprintf(`{"id":%s,"result":%s}`, m.ID, b)
				}
			}
		}
		for _, p := range pairs {
			body = strings.ReplaceAll(body, p[0], p[1])
		}
		body = reUUID.ReplaceAllStringFunc(body, func(s string) string {
			if v, ok := uuids[s]; ok {
				return v
			}
			v := fmt.Sprintf("00000000-0000-0000-0000-%012d", len(uuids)+1)
			uuids[s] = v
			return v
		})
		body = reIDs.ReplaceAllStringFunc(body, func(s string) string {
			if v, ok := ids[s]; ok {
				return v
			}
			prefix := s[:strings.IndexByte(s, '_')]
			v := fmt.Sprintf("%s_%024d", prefix, len(ids)+1)
			ids[s] = v
			return v
		})
		body = reCFRay.ReplaceAllString(body, "cf-ray: redacted")
		body = reEmail.ReplaceAllStringFunc(body, func(s string) string {
			if strings.HasSuffix(s, ".invalid") {
				return s
			}
			return "owner@example.invalid"
		})
		body = reUserID.ReplaceAllString(body, "user-synthetic")
		if !json.Valid([]byte(body)) {
			return nil, fmt.Errorf("sanitized line is not JSON: %.60q", body)
		}
		out.WriteString(dir + body + "\n")
	}
	return out.Bytes(), sc.Err()
}

// reduceConfigRead keeps of a config/read result only what the executor
// checks: the owner's configuration (trusted projects, hooks, plugins, MCP
// commands and their environment) never goes into a fixture. MCP server
// names become mcp-1, mcp-2, ... in order of first appearance.
func reduceConfigRead(raw json.RawMessage, names map[string]string) (json.RawMessage, error) {
	var cr struct {
		Config map[string]json.RawMessage `json:"config"`
		Layers []struct {
			Name           json.RawMessage            `json:"name"`
			DisabledReason *string                    `json:"disabledReason"`
			Config         map[string]json.RawMessage `json:"config"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(raw, &cr); err != nil {
		return nil, fmt.Errorf("config/read: %v", err)
	}
	reduce := func(c map[string]json.RawMessage) map[string]any {
		out := map[string]any{}
		for _, k := range []string{"default_permissions", "allow_login_shell", "web_search"} {
			if v, ok := c[k]; ok {
				out[k] = v
			}
		}
		if v, ok := c["permissions"]; ok {
			var perms map[string]json.RawMessage
			if json.Unmarshal(v, &perms) == nil {
				if p, ok := perms[ProfileName]; ok {
					out["permissions"] = map[string]json.RawMessage{ProfileName: p}
				}
			}
		}
		if v, ok := c["features"]; ok {
			var fs map[string]json.RawMessage
			if json.Unmarshal(v, &fs) == nil {
				keep := map[string]json.RawMessage{}
				for _, f := range Features {
					if fv, ok := fs[f]; ok {
						keep[f] = fv
					}
				}
				out["features"] = keep
			}
		}
		if v, ok := c["mcp_servers"]; ok {
			var servers map[string]struct {
				Enabled *bool `json:"enabled"`
			}
			if json.Unmarshal(v, &servers) == nil {
				var sorted []string
				for n := range servers {
					sorted = append(sorted, n)
				}
				sort.Strings(sorted)
				keep := map[string]any{}
				for _, n := range sorted {
					if _, ok := names[n]; !ok {
						names[n] = fmt.Sprintf("mcp-%d", len(names)+1)
					}
					s := map[string]any{"command": "/usr/bin/true"}
					if servers[n].Enabled != nil {
						s["enabled"] = *servers[n].Enabled
					}
					keep[names[n]] = s
				}
				out["mcp_servers"] = keep
			}
		}
		return out
	}
	type layer struct {
		Name           json.RawMessage `json:"name"`
		Version        string          `json:"version"`
		Config         map[string]any  `json:"config"`
		DisabledReason *string         `json:"disabledReason"`
	}
	res := struct {
		Config  map[string]any `json:"config"`
		Origins map[string]any `json:"origins"`
		Layers  []layer        `json:"layers"`
	}{Config: reduce(cr.Config), Origins: map[string]any{}, Layers: []layer{}}
	for _, l := range cr.Layers {
		res.Layers = append(res.Layers, layer{Name: l.Name, Version: "sha256:0", Config: reduce(l.Config), DisabledReason: l.DisabledReason})
	}
	return json.Marshal(res)
}

// privateMarks must never appear in a fixture.
var privateMarks = []*regexp.Regexp{
	regexp.MustCompile(`/Users/`),
	regexp.MustCompile(`/private/`),
	regexp.MustCompile(`/var/folders`),
	regexp.MustCompile(`installationId`),
	regexp.MustCompile(`"serverName"`),
	regexp.MustCompile(`cf-ray: [0-9a-f]`),
	regexp.MustCompile(`@(gmail|outlook|hotmail|qq|163|icloud)\.`),
	regexp.MustCompile(`"planType":"(?:prolite|pro|team|enterprise)"`),
	regexp.MustCompile(`\buser-[A-Za-z0-9]{12,}`),
}

func checkPrivate(name string, b []byte, extra ...string) error {
	for _, re := range privateMarks {
		if loc := re.FindIndex(b); loc != nil {
			from, to := max(0, loc[0]-60), min(len(b), loc[1]+60)
			ctx := reUUID.ReplaceAll(bytes.ReplaceAll(b[from:to], []byte("/Users/"), []byte("/U../")), []byte("<uuid>"))
			return fmt.Errorf("%s contains %q near %q", name, b[loc[0]:loc[1]], ctx)
		}
	}
	for _, u := range reUUID.FindAll(b, -1) {
		if !bytes.HasPrefix(u, []byte("00000000-0000-0000-0000-")) {
			return fmt.Errorf("%s contains the real ID %s", name, u)
		}
	}
	for _, s := range extra {
		if s != "" && bytes.Contains(b, []byte(s)) {
			return fmt.Errorf("%s contains a private value", name)
		}
	}
	return nil
}

// TestFixturesAreSanitized guards the committed fixtures.
func TestFixturesAreSanitized(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.jsonl")
	if len(files) == 0 {
		t.Fatal("no fixtures")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkPrivate(f, b); err != nil {
			t.Error(err)
		}
		if _, err := parseFixture(b); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestSanitize(t *testing.T) {
	lay := recLayout{Root: "/private/var/folders/x/T/probe", Workspace: "/private/var/folders/x/T/probe/repo",
		Data: "/private/var/folders/x/T/probe/data", Home: "/Users/someone", CodexHome: "/Users/someone/.codex"}
	raw := strings.Join([]string{
		`C> {"id":1,"method":"initialize","params":{}}`,
		`S> {"id":1,"result":{"userAgent":"probe/0.174.0 (Mac OS 15.7.9; arm64)","codexHome":"/Users/someone/.codex"}}`,
		`C> {"id":2,"method":"account/read","params":{}}`,
		`S> {"method":"remoteControl/status/changed","params":{"installationId":"x","serverName":"h.local"}}`,
		`S> {"id":2,"result":{"account":{"type":"chatgpt","email":"a.b@gmail.com","planType":"prolite"},"userId":"user-5DiGM0RzA142ugHq"}}`,
		`S> {"method":"thread/started","params":{"thread":{"id":"01a24cb6-e3c2-7cb0-99a0-546dfb313057","cwd":"/var/folders/x/T/probe/repo","path":"/Users/someone/.codex/sessions/r-01a24cb6-e3c2-7cb0-99a0-546dfb313057.jsonl"}}}`,
		`S> {"method":"item/completed","params":{"item":{"id":"msg_034ba854c7aba339016b15afdc667887d0","text":"cf-ray: a65d8aa78c1ba0ee-NRT"}}}`,
	}, "\n")
	out, err := sanitize([]byte(raw), lay, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPrivate("sanitized", out, "someone", "5DiGM0RzA142ugHq", "NRT"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{`"codexHome":"{{CODEX_HOME}}"`, `"cwd":"{{WORKSPACE}}"`, `{{CODEX_HOME}}/sessions/r-00000000-0000-0000-0000-000000000001.jsonl`,
		`"id":"00000000-0000-0000-0000-000000000001"`, `msg_000000000000000000000001`, `owner@example.invalid`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %s in\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "remoteControl") {
		t.Error("remoteControl notification kept")
	}
}

// TestConvertRecordings turns raw recordings into fixtures. It runs only
// with AGENTRELAY_CODEX_RECORDINGS=<dir>; <dir> holds <name>.log files and
// <name>.layout.json files (recLayout) next to them.
func TestConvertRecordings(t *testing.T) {
	dir := os.Getenv("AGENTRELAY_CODEX_RECORDINGS")
	if dir == "" {
		t.Skip("set AGENTRELAY_CODEX_RECORDINGS to convert recordings")
	}
	logs, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	user, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	for _, f := range logs {
		name := strings.TrimSuffix(filepath.Base(f), ".log")
		lb, err := os.ReadFile(strings.TrimSuffix(f, ".log") + ".layout.json")
		if err != nil {
			t.Logf("skip %s: no layout", name)
			continue
		}
		var lay recLayout
		if err := json.Unmarshal(lb, &lay); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out, err := sanitize(raw, lay, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		header := "# " + name + ": recorded from codex-cli 0.174.0, sanitized by TestConvertRecordings\n"
		out = append([]byte(header), out...)
		if err := checkPrivate(name, out, user, host, filepath.Base(user)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("testdata", name+".jsonl"), out, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote testdata/%s.jsonl", name)
	}
}

// fxLine is one fixture line.
type fxLine struct {
	client  bool
	process int // 1 for the first app-server process
	raw     string
	msg     message
}

type fixture struct{ lines []fxLine }

func parseFixture(b []byte) (*fixture, error) {
	fx := &fixture{}
	process := 1
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), MaxLine+16)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.TrimSpace(line) == "":
		case strings.HasPrefix(line, "# process "):
			fmt.Sscanf(line, "# process %d", &process)
		case strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "C> ") || strings.HasPrefix(line, "S> "):
			l := fxLine{client: line[0] == 'C', process: process, raw: line[3:]}
			if err := json.Unmarshal([]byte(l.raw), &l.msg); err != nil {
				return nil, fmt.Errorf("line %.50q: %v", line, err)
			}
			fx.lines = append(fx.lines, l)
		default:
			return nil, fmt.Errorf("bad line %.50q", line)
		}
	}
	return fx, sc.Err()
}

// loadFixture reads testdata/<name>.jsonl and fills in the placeholders.
func loadFixture(t *testing.T, name string, vars map[string]string) *fixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for k, v := range vars {
		esc, _ := json.Marshal(v)
		s = strings.ReplaceAll(s, "{{"+k+"}}", string(esc[1:len(esc)-1]))
	}
	if i := strings.Index(s, "{{"); i >= 0 {
		t.Fatalf("%s: unfilled placeholder near %.30q", name, s[i:])
	}
	fx, err := parseFixture([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return fx
}

// result returns the recorded result of the n-th (0-based) client request
// with method in process p.
func (fx *fixture) result(t *testing.T, method string, n int) json.RawMessage {
	t.Helper()
	ids := map[string]bool{}
	seen := 0
	for _, l := range fx.lines {
		if l.client && l.msg.Method == method && l.msg.isRequest() {
			if seen == n {
				ids[string(l.msg.ID)] = true
			}
			seen++
			continue
		}
		if !l.client && l.msg.isResponse() && ids[string(l.msg.ID)] {
			if l.msg.Error != nil {
				t.Fatalf("recorded %s failed: %v", method, l.msg.Error)
			}
			return l.msg.Result
		}
	}
	t.Fatalf("no recorded result for %s #%d", method, n)
	return nil
}

// server returns the recorded app-server messages (notifications and
// requests) whose method is in methods, in order; all of them when methods
// is empty.
func (fx *fixture) server(methods ...string) []fxLine {
	want := map[string]bool{}
	for _, m := range methods {
		want[m] = true
	}
	var out []fxLine
	for _, l := range fx.lines {
		if !l.client && l.msg.Method != "" && (len(want) == 0 || want[l.msg.Method]) {
			out = append(out, l)
		}
	}
	return out
}
