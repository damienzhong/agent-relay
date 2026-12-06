package control

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"
)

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
		return 0, errors.New("control: no peer pid")
	}
	return pid, nil
}
