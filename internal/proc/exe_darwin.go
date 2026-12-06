package proc

import (
	"bytes"
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ExecutablePath returns the real path of the program pid runs: the path
// that was given to execve, read with the kern.procargs2 sysctl (as ps
// does, without cgo), with symlinks resolved. Unlike argv[0] (ps comm and
// args) it cannot be set by whoever starts the process. The kernel keeps it
// in the process's own argument area, though, so a process able to rewrite
// its memory could change it: use it next to facts only the kernel keeps,
// such as ParentChain and the sandbox state. It fails for processes of
// other users and when the path given to execve was relative.
func ExecutablePath(pid int) (string, error) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", fmt.Errorf("proc: arguments of %d: %w", pid, err)
	}
	// The area starts with argc (a 32-bit int), then the path given to
	// execve, NUL-terminated.
	if len(b) < 5 {
		return "", fmt.Errorf("proc: no executable path for %d", pid)
	}
	path := b[4:]
	if i := bytes.IndexByte(path, 0); i >= 0 {
		path = path[:i]
	}
	if !filepath.IsAbs(string(path)) {
		return "", fmt.Errorf("proc: executable path of %d is not absolute", pid)
	}
	real, err := filepath.EvalSymlinks(string(path))
	if err != nil {
		return "", fmt.Errorf("proc: executable of %d: %w", pid, err)
	}
	return real, nil
}
