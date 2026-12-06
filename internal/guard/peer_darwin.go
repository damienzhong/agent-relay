package guard

import (
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// libSystem functions, loaded with purego so the build stays CGO_ENABLED=0.
var lib struct {
	once sync.Once
	err  error
	// int proc_pidpath(int pid, void *buffer, uint32_t buffersize)
	procPidpath func(pid int32, buf *byte, size uint32) int32
	// int sandbox_check(pid_t pid, const char *operation, enum sandbox_filter_type type, ...)
	// Called with operation NULL and SANDBOX_FILTER_NONE, so no variadic
	// arguments follow (the darwin/arm64 ABI puts those on the stack).
	sandboxCheck func(pid int32, operation *byte, filter int32) int32
}

func loadLib() error {
	lib.once.Do(func() {
		h, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			lib.err = fmt.Errorf("guard: load libSystem: %w", err)
			return
		}
		for _, name := range []string{"proc_pidpath", "sandbox_check"} {
			if _, err := purego.Dlsym(h, name); err != nil {
				lib.err = fmt.Errorf("guard: libSystem has no %s: %w", name, err)
				return
			}
		}
		purego.RegisterLibFunc(&lib.procPidpath, h, "proc_pidpath")
		purego.RegisterLibFunc(&lib.sandboxCheck, h, "sandbox_check")
	})
	return lib.err
}

// procPathMax is PROC_PIDPATHINFO_MAXSIZE (4 * MAXPATHLEN).
const procPathMax = 4 * 1024

// ProcPath returns the path of the executable pid runs, as the kernel
// records it (proc_pidpath). Unlike argv[0] or ps comm, the process cannot
// choose it.
func ProcPath(pid int) (string, error) {
	if err := loadLib(); err != nil {
		return "", err
	}
	buf := make([]byte, procPathMax)
	n := lib.procPidpath(int32(pid), &buf[0], uint32(len(buf)))
	if n <= 0 || int(n) > len(buf) {
		return "", fmt.Errorf("guard: no executable path for pid %d", pid)
	}
	return string(buf[:n]), nil
}

// Sandboxed reports whether pid runs inside a sandbox (sandbox_check with
// no operation). sandbox-exec execs into the command it wraps, so the
// process name says nothing; the kernel's sandbox state does.
func Sandboxed(pid int) (bool, error) {
	if err := loadLib(); err != nil {
		return false, err
	}
	switch r := lib.sandboxCheck(int32(pid), nil, 0); {
	case r == 0:
		return false, nil
	case r > 0:
		return true, nil
	default:
		return false, fmt.Errorf("guard: sandbox state of pid %d unknown", pid)
	}
}

// peerPID returns the PID of the process on the other end of c, recorded by
// the kernel when it connected (LOCAL_PEERPID).
func peerPID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var pid int
	var serr error
	if err := raw.Control(func(fd uintptr) {
		pid, serr = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	}); err != nil {
		return 0, err
	}
	if serr != nil {
		return 0, serr
	}
	if pid <= 0 {
		return 0, errors.New("guard: no peer pid")
	}
	return pid, nil
}
