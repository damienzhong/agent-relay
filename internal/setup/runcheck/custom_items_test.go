package runcheck

import (
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/setup"
)

func TestCustomItems(t *testing.T) {
	status := func(items []setup.Item) string {
		s := ""
		for _, it := range items {
			s += string(it.Status)[:1]
		}
		return s
	}
	for _, c := range []struct {
		res           executor.Result
		read, command bool
		want, code    string
	}{
		{executor.Result{Outcome: executor.Succeeded}, true, true, "pppp", ""},
		{executor.Result{Outcome: executor.Failed, ErrorCode: "custom_key"}, false, false, "ftt", "custom_key"},
		{executor.Result{Outcome: executor.Succeeded}, true, false, "ppf", "no_command"},
		{executor.Result{Outcome: executor.Succeeded}, false, true, "pf", "no_read"},
	} {
		items := customItems(c.res, c.read, c.command)
		got := status(items)
		if len(got) < len(c.want) || got[:len(c.want)] != c.want {
			t.Errorf("%+v: %s, want %s", c, got, c.want)
		}
		for _, it := range items {
			if it.Status == setup.Fail && it.Code != c.code {
				t.Errorf("%+v: code %q", c, it.Code)
			}
		}
	}
}
