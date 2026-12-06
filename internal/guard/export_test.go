package guard

import "time"

// Internals the external tests (package guard_test, which can import
// guardtest) use.

const (
	MsgNoInput     = msgNoInput
	MsgUnreachable = msgUnreachable
	MsgTimeout     = msgTimeout
	MsgRefused     = msgRefused
	DefaultCancel  = defaultCancel
)

// SetTimeouts shortens the hook deadlines and returns a function restoring
// them.
func SetTimeouts(normal, proxy time.Duration) (restore func()) {
	n, p := normalTimeout, proxyTimeout
	normalTimeout, proxyTimeout = normal, proxy
	return func() { normalTimeout, proxyTimeout = n, p }
}

// KeepSocketOnClose makes Close leave the socket file, as a crashed
// instance would.
func (s *Server) KeepSocketOnClose() { s.ln.SetUnlinkOnClose(false) }
