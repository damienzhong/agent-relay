package team

import "testing"

// A result card is green only for a clean pass: the report says 通过, has
// checks, every one ran and none failed. 退回 or a failed check is red;
// anything else open (a gap, no table, an empty table, 需要产品决策,
// a conclusion AgentRelay cannot read) is orange.
func TestCardLevel(t *testing.T) {
	ev := func(table bool, total, failed int, gaps ...string) *Evidence {
		return &Evidence{Table: table, Total: total, Failed: failed, Gaps: gaps}
	}
	for _, c := range []struct {
		name    string
		verdict string
		e       *Evidence
		want    int
	}{
		{"clean pass", "通过", ev(true, 3, 0), LevelOK},
		{"pass with a gap", "通过", ev(true, 3, 0, "Excel"), LevelCaution},
		{"pass with a failure", "通过", ev(true, 3, 1), LevelProblem},
		{"pass without a table", "通过", ev(false, 0, 0), LevelCaution},
		{"pass with an empty table", "通过", ev(true, 0, 0), LevelCaution},
		{"pass without evidence", "通过", nil, LevelCaution},
		{"sent back, all passed", "退回", ev(true, 2, 0), LevelProblem},
		{"sent back, no evidence", "退回", nil, LevelProblem},
		{"product decision, all passed", "需要产品决策", ev(true, 2, 0), LevelCaution},
		{"unknown conclusion", "见报告", ev(true, 2, 0), LevelCaution},
		{"failure beats a product decision", "需要产品决策", ev(true, 2, 1), LevelProblem},
	} {
		if got := cardLevel(c.verdict, c.e); got != c.want {
			t.Errorf("%s: level %d, want %d", c.name, got, c.want)
		}
	}
}
