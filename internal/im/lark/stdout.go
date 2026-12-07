package lark

import (
	"bufio"
	"io"
	"os"
	"strings"
	"sync"
)

// The Lark SDK writes to standard output in two places this package
// cannot configure: registration.RegisterApp prints "tenant brand: <brand>"
// while it polls (design「扫码新建」: 后台屏蔽这行输出), and
// dispatcher.NewEventDispatcher logs "[Info] [event-dispatch is ready]"
// with a logger made before options apply. QuietStdout drops those lines.
//
// Everything else the SDK could print goes through loggers this package
// sets (quiet, see sdkLogger).

var (
	stdoutOnce sync.Once
	stdoutDone chan struct{}
	stdoutPipe *os.File
	stdoutOrig *os.File
)

// QuietStdout replaces os.Stdout, once per process, with a pipe whose
// lines are copied to the original standard output except the SDK's lines
// above. Call it before the SDK is used (New does). Lines are passed on
// whole, in order; a line without a trailing newline waits for it.
func QuietStdout() {
	stdoutOnce.Do(func() {
		r, w, err := os.Pipe()
		if err != nil {
			return
		}
		stdoutOrig, stdoutPipe = os.Stdout, w
		stdoutDone = make(chan struct{})
		os.Stdout = w
		go func() {
			defer close(stdoutDone)
			FilterSDKLines(r, stdoutOrig)
		}()
	})
}

// FilterSDKLines copies r to w line by line, leaving out the lines the
// SDK prints (SDKLine). It keeps reading after w fails, so writers to r
// never block.
func FilterSDKLines(r io.Reader, w io.Writer) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if line != "" && !SDKLine(line) {
			_, _ = io.WriteString(w, line)
		}
		if err != nil {
			return
		}
	}
}

// SDKLine reports whether line is one the SDK prints to standard output.
func SDKLine(line string) bool {
	s := strings.TrimRight(line, "\r\n")
	return strings.HasPrefix(s, "tenant brand:") || strings.HasSuffix(s, "[Info] [event-dispatch is ready]")
}

// FlushStdout restores os.Stdout and waits until every line written to the
// pipe has been passed on. Call it right before the process exits (the
// background's last step, or a test's child process); the SDK's lines are
// not filtered afterwards.
func FlushStdout() {
	if stdoutPipe == nil {
		return
	}
	os.Stdout = stdoutOrig
	stdoutPipe.Close()
	<-stdoutDone
}
