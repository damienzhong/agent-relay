package launchd

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fake struct {
	status int
	err    error
	calls  []string
}

func (f *fake) run(_ context.Context, args ...string) ([]byte, int, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	return []byte("Bad request.\nCould not find service\n"), f.status, f.err
}

func TestLoadedAndKickstart(t *testing.T) {
	target := "gui/501/" + Label
	for _, c := range []struct {
		name   string
		status int
		err    error
		loaded bool
		fails  bool
	}{
		{"loaded", 0, nil, true, false},
		{"not registered or turned off", 113, nil, false, false},
		{"other launchctl failure", 5, nil, false, true},
		{"launchctl missing", -1, errors.New("exec: not found"), false, true},
	} {
		f := &fake{status: c.status, err: c.err}
		loaded, err := Loaded(context.Background(), f.run, 501)
		if loaded != c.loaded || (err != nil) != c.fails {
			t.Errorf("%s: Loaded = %v, %v", c.name, loaded, err)
		}
		kerr := Kickstart(context.Background(), f.run, 501)
		if (kerr != nil) != (c.status != 0 || c.err != nil) {
			t.Errorf("%s: Kickstart = %v", c.name, kerr)
		}
		if want := "print " + target + "\nkickstart " + target; strings.Join(f.calls, "\n") != want {
			t.Errorf("%s: calls %q", c.name, f.calls)
		}
	}
}
