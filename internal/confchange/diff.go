package confchange

import (
	"crypto/sha256"
	"strings"
)

func sha(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

// Line is one line of a change as shown: " " kept, "-" removed, "+" added.
type Line struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

// maxDiffLines bounds the lines compared one by one; past it the whole
// old text is removed and the new one added.
const maxDiffLines = 2000

// context lines kept around a change.
const diffContext = 3

// Diff is a line diff of a and b (longest common subsequence), kept lines
// far from a change folded into one "…" line.
func Diff(a, b string) []Line {
	x, y := lines(a), lines(b)
	var all []Line
	if len(x) > maxDiffLines || len(y) > maxDiffLines {
		for _, l := range x {
			all = append(all, Line{"-", l})
		}
		for _, l := range y {
			all = append(all, Line{"+", l})
		}
		return all
	}
	n, m := len(x), len(y)
	dp := make([][]int32, n+1)
	for i := range dp {
		dp[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case x[i] == y[j]:
			all = append(all, Line{" ", x[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			all = append(all, Line{"-", x[i]})
			i++
		default:
			all = append(all, Line{"+", y[j]})
			j++
		}
	}
	for ; i < n; i++ {
		all = append(all, Line{"-", x[i]})
	}
	for ; j < m; j++ {
		all = append(all, Line{"+", y[j]})
	}
	// Fold kept lines more than diffContext away from a change.
	near := make([]bool, len(all))
	for k, l := range all {
		if l.Op != " " {
			for d := -diffContext; d <= diffContext; d++ {
				if k+d >= 0 && k+d < len(all) {
					near[k+d] = true
				}
			}
		}
	}
	var out []Line
	folded := false
	for k, l := range all {
		if near[k] {
			out = append(out, l)
			folded = false
		} else if !folded {
			out = append(out, Line{"…", ""})
			folded = true
		}
	}
	return out
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}
