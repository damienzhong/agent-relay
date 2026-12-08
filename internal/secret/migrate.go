package secret

import (
	"errors"
	"strings"
)

// Store is where secrets are kept: File, or a fake in tests.
type Store interface {
	Get(service, account string) (string, error)
	Set(service, account, value string) error
	Delete(service, account string) error
}

// Source is where an earlier version kept them: Keychain, or a fake in
// tests.
type Source interface {
	Get(service, account string) (string, error)
	Delete(service, account string) error
}

// Moved is what Migrate did with one reference.
type Moved struct {
	Ref string // "<service>/<account>"
	// Outcome: "moved" (into dst, the keychain item deleted), "kept"
	// (moved, but the keychain item could not be deleted), "locked" (the
	// item belongs to another program, -25293: left alone), "failed"
	// (another keychain or file error: left alone).
	Outcome string
}

// Migrate moves the secrets at refs ("<service>/<account>") that dst
// lacks from src: a readable one is written to dst and then deleted from
// src; an unreadable one is skipped. A reference dst has, or src does not,
// is not reported. Nothing else in src is read or written.
func Migrate(dst Store, src Source, refs []string) []Moved {
	var out []Moved
	seen := map[string]bool{}
	for _, ref := range refs {
		service, account, ok := strings.Cut(ref, "/")
		if !ok || service == "" || account == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		if v, err := dst.Get(service, account); err == nil && v != "" {
			continue
		} else if err != nil && !errors.Is(err, ErrNotFound) {
			out = append(out, Moved{Ref: ref, Outcome: "failed"})
			continue
		}
		v, err := src.Get(service, account)
		switch {
		case errors.Is(err, ErrNotFound):
			continue
		case errors.Is(err, ErrAccessDenied):
			out = append(out, Moved{Ref: ref, Outcome: "locked"})
			continue
		case err != nil || v == "":
			out = append(out, Moved{Ref: ref, Outcome: "failed"})
			continue
		}
		if err := dst.Set(service, account, v); err != nil {
			out = append(out, Moved{Ref: ref, Outcome: "failed"})
			continue
		}
		m := Moved{Ref: ref, Outcome: "moved"}
		if err := src.Delete(service, account); err != nil {
			m.Outcome = "kept"
		}
		out = append(out, m)
	}
	return out
}
