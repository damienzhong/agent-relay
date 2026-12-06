package app

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// AlreadyRunningError means another background holds the data directory's
// lock. PID is the one it wrote, 0 when unknown.
type AlreadyRunningError struct {
	PID int
}

func (e *AlreadyRunningError) Error() string {
	if e.PID > 0 {
		return fmt.Sprintf("app: another background is running (pid %d)", e.PID)
	}
	return "app: another background is running"
}

// instanceLock is the single-instance lock: flock on agentrelay.lock,
// held while the background runs. The kernel drops it when the process
// exits, however it exits; the file descriptor is close-on-exec, so
// executor processes never inherit it.
type instanceLock struct {
	f *os.File
}

func acquire(path string) (*instanceLock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("app: lock file: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			b, _ := os.ReadFile(path)
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			return nil, &AlreadyRunningError{PID: pid}
		}
		return nil, fmt.Errorf("app: lock: %w", err)
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return &instanceLock{f: f}, nil
}

func (l *instanceLock) release() { l.f.Close() }
