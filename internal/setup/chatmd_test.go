package setup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The conversation page draws an answer's Markdown as Lark does (web/chat.js
// md): lists keep their numbers across blank lines and sub-lists, nest by
// indentation, and indented lines stay under their item. Runs the page's
// own function under node; skipped where there is no node.
func TestChatMarkdown(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	src, err := os.ReadFile(filepath.Join("web", "chat.js"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i, j := strings.Index(s, "  function md(text) {"), strings.Index(s, "  // evidence is what 证据 holds")
	if i < 0 || j < i {
		t.Fatal("md not found in chat.js")
	}
	cases := []struct{ in, want string }{
		{"1. a\n\n2. b\n\n3. c", `<ol start="1"><li>a</li><li>b</li><li>c</li></ol>`},
		{"3. x\n4. y", `<ol start="3"><li>x</li><li>y</li></ol>`},
		{"1. a\n   1. b\n   2. c\n2. d", `<ol start="1"><li>a<ol start="1"><li>b</li><li>c</li></ol></li><li>d</li></ol>`},
		{"1. **决定**：\n   1. 合并。\n      - A. 现在\n      - B. 以后\n2. 无", `<ol start="1"><li><b>决定</b>：<ol start="1"><li>合并。<ul><li>A. 现在</li><li>B. 以后</li></ul></li></ol></li><li>无</li></ol>`},
		{"2. 看：\n   - `a`\n\n   想看就装。\n3. 定", `<li>看：<ul><li><code>a</code></li></ul><p class="ar-lip">想看就装。</p></li><li>定</li>`},
		{"说明：\n- a\n- b", `<p>说明：</p><ul><li>a</li><li>b</li></ul>`},
		{"- a\n\n结尾", `</ul><p>结尾</p>`},
		{"## 证据\n- x", `<p class="ar-h">证据</p><ul><li>x</li></ul>`},
		{"1. 跑：\n   ```\n   go test\n   ```\n2. 好", `<li>跑：<pre class="ar-code"><code>go test</code></pre></li><li>好</li>`},
		{"看 https://a.com/x?a=1&b=2。好", `看 <a href="https://a.com/x?a=1&amp;b=2" target="_blank" rel="noopener noreferrer">https://a.com/x?a=1&amp;b=2</a>。好`},
		{"[文档](https://b.com/d) `https://no.com`", `<a href="https://b.com/d" target="_blank" rel="noopener noreferrer">文档</a> <code>https://no.com</code>`},
		{"<b>x</b> **y**", `&lt;b&gt;x&lt;/b&gt; <b>y</b>`},
	}
	var js strings.Builder
	js.WriteString("const esc=(s)=>String(s).replace(/[&<>\"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','\"':'&quot;'})[c]);\n")
	js.WriteString(s[i:j])
	js.WriteString("\nconst cases=JSON.parse(process.argv[1]);process.stdout.write(JSON.stringify(cases.map(md)));\n")
	var in []string
	for _, c := range cases {
		in = append(in, c.in)
	}
	arg, _ := json.Marshal(in)
	out, err := exec.Command(node, "-e", js.String(), string(arg)).Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil || len(got) != len(cases) {
		t.Fatalf("output %s %v", out, err)
	}
	for k, c := range cases {
		if !strings.Contains(got[k], c.want) {
			t.Errorf("%q\n got  %s\n want %s", c.in, got[k], c.want)
		}
	}
}
