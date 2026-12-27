package executor

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// AtLeast reports whether CLI version v is min or newer: dotted numbers
// compared part by part, a pre-release (0.178.0-alpha.5) coming just before
// its version. A version it cannot read is not at least any.
//
// The CLIs update themselves, so no list of versions is kept: each has the
// first version that works, and every run checks what the CLI really does.
func AtLeast(v, min string) bool {
	a, preA, okA := parseVersion(v)
	b, preB, okB := parseVersion(min)
	if !okA || !okB {
		return false
	}
	for len(a) < len(b) {
		a = append(a, 0)
	}
	for len(b) < len(a) {
		b = append(b, 0)
	}
	if c := slices.Compare(a, b); c != 0 {
		return c > 0
	}
	return !preA || preB
}

func parseVersion(v string) (nums []uint64, pre, ok bool) {
	v, build, hasBuild := strings.Cut(v, "+")
	num, tag, pre := strings.Cut(v, "-")
	if hasBuild && build == "" || pre && tag == "" {
		return nil, false, false
	}
	for _, p := range strings.Split(num, ".") {
		n, err := strconv.ParseUint(p, 10, 63)
		if err != nil {
			return nil, false, false
		}
		nums = append(nums, n)
	}
	return nums, pre, true
}

// BrewCurrent returns Homebrew's link to cli for a saved path in one of its
// version folders (<prefix>/Caskroom/<name>/<version>/…, or Cellar), which
// an upgrade deletes. "" when bin is no such path or there is no link.
func BrewCurrent(bin, cli string) string {
	for _, dir := range []string{"/Caskroom/", "/Cellar/"} {
		if prefix, _, ok := strings.Cut(bin, dir); ok {
			link := filepath.Join(prefix, "bin", cli)
			if _, err := os.Stat(link); err == nil {
				return link
			}
		}
	}
	return ""
}
