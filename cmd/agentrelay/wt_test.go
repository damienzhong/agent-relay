package main

import (
	"reflect"
	"testing"

	"agentrelay/internal/wt"
)

func TestParseWT(t *testing.T) {
	for _, c := range []struct {
		args []string
		want wt.Request
		dir  string
		bad  bool
	}{
		{args: []string{"sites"}, want: wt.Request{Cmd: "sites"}},
		{args: []string{"status", "a", "b"}, want: wt.Request{Cmd: "status", Sites: []string{"a", "b"}}},
		{args: []string{"text", "logs-qa", "/search?q=x"}, want: wt.Request{Cmd: "text", Site: "logs-qa", Path: "/search?q=x"}},
		{args: []string{"shot", "--full", "logs-qa"}, want: wt.Request{Cmd: "shot", Site: "logs-qa", Full: true}},
		{args: []string{"fetch", "-X", "POST", "-d", `{"q":1}`, "-H", "Accept: application/json", "db", "/api/q", "--data-dir", "/tmp/d"},
			want: wt.Request{Cmd: "fetch", Site: "db", Path: "/api/q", Method: "POST", Data: `{"q":1}`, Headers: []string{"Accept: application/json"}}, dir: "/tmp/d"},
		{args: []string{}, bad: true},
		{args: []string{"text"}, bad: true},
		{args: []string{"text", "a", "b", "c"}, bad: true},
		{args: []string{"text", "-X", "POST", "a"}, bad: true},
		{args: []string{"fetch", "--full", "a"}, bad: true},
		{args: []string{"rm", "a"}, bad: true},
		{args: []string{"fetch", "-X"}, bad: true},
	} {
		got, dir, err := parseWT(c.args)
		if c.bad {
			if err == nil {
				t.Errorf("%q accepted: %+v", c.args, got)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) || dir != c.dir {
			t.Errorf("%q: %+v %q %v", c.args, got, dir, err)
		}
	}
}
