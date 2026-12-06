package guard

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// Main is `agentrelay guard`: it reads the hook input from stdin, asks the
// service at AGENTRELAY_SOCKET and returns the exit code (ExitAllow or
// ExitBlock). On ExitBlock it writes what the model is told to stderr; it
// never writes stdout, which kiro-cli would add to the model's context.
// Anything that keeps it from getting a verdict blocks.
func Main(stdin io.Reader, stderr io.Writer, getenv func(string) string) int {
	start := time.Now()
	deadline := start.Add(normalTimeout)
	input, err := readInput(stdin, deadline)
	if err != nil {
		return block(stderr, msgNoInput)
	}
	sock, task, run := getenv(EnvSocket), getenv(EnvTask), getenv(EnvRun)
	if sock == "" || task == "" || run == "" {
		return block(stderr, msgUnreachable)
	}
	d := net.Dialer{Deadline: deadline}
	conn, err := d.Dial("unix", sock)
	if err != nil {
		return block(stderr, msgUnreachable)
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return block(stderr, msgBroken)
	}
	// One line: the input is compacted, and without HTML escaping it does
	// not grow.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(request{Task: task, Run: run, Input: input}); err != nil {
		return block(stderr, msgBroken)
	}
	if _, err := conn.Write(buf.Bytes()); err != nil {
		return block(stderr, timeoutOr(err, msgBroken))
	}
	r := bufio.NewReader(conn)
	for {
		line, err := readLine(r, maxReply)
		if err != nil {
			return block(stderr, timeoutOr(err, msgBroken))
		}
		var rep reply
		if err := json.Unmarshal(line, &rep); err != nil {
			return block(stderr, msgBroken)
		}
		if rep.Wait {
			if err := conn.SetDeadline(start.Add(proxyTimeout)); err != nil {
				return block(stderr, msgBroken)
			}
			continue
		}
		switch {
		case rep.Exit == nil:
			return block(stderr, msgBroken)
		case *rep.Exit == ExitAllow:
			return ExitAllow
		case rep.Stderr == "":
			return block(stderr, defaultDecline)
		default:
			return block(stderr, rep.Stderr)
		}
	}
}

func block(stderr io.Writer, msg string) int {
	fmt.Fprintln(stderr, msg)
	return ExitBlock
}

func timeoutOr(err error, msg string) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() || errors.Is(err, os.ErrDeadlineExceeded) {
		return msgTimeout
	}
	return msg
}

// readInput reads one JSON object from r before deadline. kiro-cli closes
// stdin after writing it; the decoder does not need the end of input.
func readInput(r io.Reader, deadline time.Time) (json.RawMessage, error) {
	type result struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan result, 1)
	go func() {
		dec := json.NewDecoder(io.LimitReader(r, MaxInput))
		var raw json.RawMessage
		err := dec.Decode(&raw)
		ch <- result{raw, err}
	}()
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}
		if b := bytes.TrimSpace(res.raw); len(b) == 0 || b[0] != '{' {
			return nil, errors.New("guard: hook input is not a JSON object")
		}
		return res.raw, nil
	case <-t.C:
		return nil, errors.New("guard: no hook input")
	}
}

// readLine reads one line of at most max bytes, without the newline.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		line = append(line, chunk...)
		if len(line) > max {
			return nil, errors.New("guard: line too long")
		}
		if !isPrefix {
			return line, nil
		}
	}
}
