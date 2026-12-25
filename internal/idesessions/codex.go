package idesessions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/proc"
)

// Codex is what /list, /use and copy cleanup need from Codex: the owner's
// threads in ~/.codex, by working directory (verification/task-1-v4.md
// P34, P37). Tests use a fake.
type Codex interface {
	// List returns the threads whose working directory is exactly one of
	// cwds, newest update first.
	List(ctx context.Context, cwds []string) ([]Thread, error)
	// Fork copies thread id into a new thread with working directory cwd;
	// the original is not changed.
	Fork(ctx context.Context, id, cwd string) (string, error)
	// Delete deletes thread id.
	Delete(ctx context.Context, id string) error
	// Turns returns the last n turns of thread id, oldest first, with the
	// owner's and the assistant's text only.
	Turns(ctx context.Context, id string, n int) ([]Turn, error)
}

// Thread is one Codex thread in a listing.
type Thread struct {
	ID      string
	Name    string
	Preview string // usually the first message
	Cwd     string
	Updated time.Time
}

// listSources are the thread sources /list shows: every kind except
// sub-agents (thread/list's default would be the interactive ones only).
var listSources = []string{"cli", "vscode", "exec", "appServer"}

// listLimit bounds one thread/list page.
const listLimit = 50

// AppServer is Codex through `codex app-server` (codex-cli 0.174.0's
// protocol, `codex app-server generate-ts`). Every call starts one
// app-server process, initializes it, makes its requests and lets it exit
// (it writes thread records on the way out). No turn is ever started, so
// nothing runs in a sandbox and no model is called.
type AppServer struct {
	// Bin is the configured codex CLI; every call resolves its real path
	// and refuses a version codexapp.Accepts does not take.
	Bin string
	// CodexHome is the shared ~/.codex.
	CodexHome string
	// Env is the process environment (PATH, HOME, USER, TMPDIR, LANG);
	// nothing else is inherited.
	Env executor.Env
	// Dir is the working directory of the process, a directory that is
	// not a workspace (<AppData>/ide-import); it is made when missing.
	Dir string
	// Timeout bounds one call with its process; 0 is one minute.
	Timeout time.Duration
}

var _ Codex = (*AppServer)(nil)

// List implements Codex.
func (a *AppServer) List(ctx context.Context, cwds []string) ([]Thread, error) {
	if len(cwds) == 0 {
		return nil, nil
	}
	var res struct {
		Data []struct {
			ID             string  `json:"id"`
			Name           *string `json:"name"`
			Preview        string  `json:"preview"`
			Cwd            string  `json:"cwd"`
			UpdatedAt      int64   `json:"updatedAt"`
			Ephemeral      bool    `json:"ephemeral"`
			ParentThreadID *string `json:"parentThreadId"`
		} `json:"data"`
	}
	err := a.session(ctx, func(ctx context.Context, c *rpcConn) error {
		return c.call(ctx, "thread/list", map[string]any{
			"cwd": cwds, "limit": listLimit, "sortKey": "updated_at", "sortDirection": "desc",
			"sourceKinds": listSources, "archived": false,
		}, &res)
	})
	if err != nil {
		return nil, err
	}
	var out []Thread
	for _, d := range res.Data {
		if d.Ephemeral || d.ParentThreadID != nil && *d.ParentThreadID != "" || !idPattern.MatchString(d.ID) {
			continue
		}
		t := Thread{ID: d.ID, Preview: d.Preview, Cwd: filepath.Clean(d.Cwd), Updated: time.Unix(d.UpdatedAt, 0)}
		if d.Name != nil {
			t.Name = *d.Name
		}
		out = append(out, t)
	}
	return out, nil
}

// Fork implements Codex. The fork is persisted (not ephemeral) so that the
// executor's thread/resume finds it in another process.
func (a *AppServer) Fork(ctx context.Context, id, cwd string) (string, error) {
	var res struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	err := a.session(ctx, func(ctx context.Context, c *rpcConn) error {
		return c.call(ctx, "thread/fork", map[string]any{"threadId": id, "cwd": cwd, "ephemeral": false, "excludeTurns": true}, &res)
	})
	if err != nil {
		return "", err
	}
	if !idPattern.MatchString(res.Thread.ID) {
		return "", errors.New("idesessions: thread/fork returned no usable thread")
	}
	return res.Thread.ID, nil
}

// Delete implements Codex.
func (a *AppServer) Delete(ctx context.Context, id string) error {
	return a.session(ctx, func(ctx context.Context, c *rpcConn) error {
		return c.call(ctx, "thread/delete", map[string]any{"threadId": id}, nil)
	})
}

// Models lists the models the owner's account can use and the efforts each
// takes; the owner's configured model is the default one.
func (a *AppServer) Models(ctx context.Context) ([]executor.Model, error) {
	var out []executor.Model
	err := a.session(ctx, func(ctx context.Context, c *rpcConn) error {
		var conf struct {
			Config struct {
				Model  *string `json:"model"`
				Effort *string `json:"model_reasoning_effort"`
			} `json:"config"`
		}
		if err := c.call(ctx, "config/read", map[string]any{"includeLayers": false}, &conf); err != nil {
			return err
		}
		str := func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		}
		var err error
		out, err = codexapp.Models(ctx, func(ctx context.Context, method string, params any) (json.RawMessage, error) {
			var raw json.RawMessage
			err := c.call(ctx, method, params, &raw)
			return raw, err
		}, str(conf.Config.Model), str(conf.Config.Effort))
		return err
	})
	return out, err
}

// Turns implements Codex.
func (a *AppServer) Turns(ctx context.Context, id string, n int) ([]Turn, error) {
	var res struct {
		Data []struct {
			Items []json.RawMessage `json:"items"`
		} `json:"data"`
	}
	err := a.session(ctx, func(ctx context.Context, c *rpcConn) error {
		return c.call(ctx, "thread/turns/list", map[string]any{"threadId": id, "limit": n, "sortDirection": "desc", "itemsView": "full"}, &res)
	})
	if err != nil {
		return nil, err
	}
	var turns []Turn
	for i := len(res.Data) - 1; i >= 0; i-- { // the page is newest first
		var t Turn
		for _, raw := range res.Data[i].Items {
			var item struct {
				Type    string          `json:"type"`
				Text    string          `json:"text"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(raw, &item) != nil {
				continue
			}
			switch item.Type {
			case "userMessage":
				t.User = joinText(t.User, contentText(item.Content))
			case "agentMessage":
				if text := strings.TrimSpace(item.Text); text != "" {
					t.Assistant = joinText(t.Assistant, text)
					t.Last = text
				}
			}
		}
		if t.User != "" || t.Assistant != "" {
			turns = append(turns, t)
		}
	}
	return turns, nil
}

func joinText(a, b string) string {
	switch {
	case b == "":
		return a
	case a == "":
		return b
	}
	return a + "\n\n" + b
}

// session runs fn against a fresh, initialized app-server process.
func (a *AppServer) session(ctx context.Context, fn func(ctx context.Context, c *rpcConn) error) error {
	timeout := a.Timeout
	if timeout <= 0 {
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bin, version, err := codexapp.Resolve(a.Bin)
	if err != nil {
		return err
	}
	if !codexapp.Accepts(version) {
		return fmt.Errorf("idesessions: codex-cli %s is not accepted", version)
	}
	if a.Dir != "" {
		if err := os.MkdirAll(a.Dir, 0o700); err != nil {
			return err
		}
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return err
	}
	// Hooks are the owner's lifecycle commands; none of them is wanted for
	// a listing or a fork.
	cmd := exec.Command(bin, "app-server", "--listen", "stdio://", "--config", "features.hooks=false")
	cmd.Dir = a.Dir
	cmd.Env = executor.Request{Env: a.Env}.CodexEnv(a.CodexHome)
	cmd.Stdin, cmd.Stdout = inR, outW // stderr is discarded: it may echo thread content
	g, err := proc.Start(cmd)
	inR.Close()
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		return err
	}
	c := newRPCConn(inW, outR)
	defer func() {
		// Closing stdin ends app-server; keep reading meanwhile so it never
		// blocks on a full stdout.
		inW.Close()
		drained := make(chan struct{})
		go func() { c.wait(); close(drained) }()
		select {
		case <-g.Exited():
		case <-time.After(10 * time.Second):
		}
		g.Stop(proc.Grace)
		outR.Close()
		<-drained
	}()
	if err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "agentrelay", "title": "AgentRelay", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": false, "requestAttestation": false},
	}, nil); err != nil {
		return err
	}
	if err := c.send(map[string]any{"method": "initialized"}); err != nil {
		return err
	}
	return fn(ctx, c)
}

// rpcConn is a JSON-RPC connection over app-server's stdin and stdout,
// with one call at a time. Server requests (none are expected without a
// turn) are refused; notifications are skipped.
type rpcConn struct {
	w      io.Writer
	wmu    sync.Mutex
	lines  chan []byte
	done   chan struct{}
	nextID int64
}

func newRPCConn(w io.Writer, r io.Reader) *rpcConn {
	c := &rpcConn{w: w, lines: make(chan []byte), done: make(chan struct{})}
	go func() {
		defer close(c.done)
		br := bufio.NewReaderSize(r, 64<<10)
		for {
			line, err := readLine(br)
			if len(line) > 0 {
				c.lines <- append([]byte(nil), line...)
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

// wait drains the reader once the process is gone.
func (c *rpcConn) wait() {
	for {
		select {
		case <-c.lines:
		case <-c.done:
			return
		}
	}
}

func (c *rpcConn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(append(b, '\n'))
	return err
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return "app-server error " + strconv.Itoa(e.Code) + ": " + e.Message
}

// call sends one request and waits for its response; out may be nil.
func (c *rpcConn) call(ctx context.Context, method string, params, out any) error {
	c.nextID++
	id := c.nextID
	if err := c.send(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return fmt.Errorf("idesessions: %s: %w", method, err)
	}
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("idesessions: %s: %w", method, ctx.Err())
		case <-c.done:
			return fmt.Errorf("idesessions: %s: app-server closed its output", method)
		case line := <-c.lines:
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  *rpcError       `json:"error"`
			}
			if json.Unmarshal(line, &m) != nil || len(m.ID) == 0 {
				continue // a notification or noise
			}
			if m.Method != "" { // a server request: nothing here can answer it
				_ = c.send(map[string]any{"id": m.ID, "error": rpcError{Code: -32601, Message: "not supported by this client"}})
				continue
			}
			if string(m.ID) != strconv.FormatInt(id, 10) {
				continue
			}
			if m.Error != nil {
				return fmt.Errorf("idesessions: %s: %w", method, m.Error)
			}
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(m.Result, out); err != nil {
				return fmt.Errorf("idesessions: %s: %w", method, err)
			}
			return nil
		}
	}
}
