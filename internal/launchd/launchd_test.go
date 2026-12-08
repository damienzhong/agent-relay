package launchd

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fake struct {
	out    string
	status int
	err    error
	calls  []string
}

func (f *fake) run(_ context.Context, args ...string) ([]byte, int, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	return []byte(f.out), f.status, f.err
}

func TestLookupAndKickstart(t *testing.T) {
	target := "gui/501/" + Label
	for _, c := range []struct {
		name   string
		status int
		err    error
		loaded bool
		fails  bool
	}{
		{"loaded", 0, nil, true, false},
		{"not loaded or turned off", 113, nil, false, false},
		{"other launchctl failure", 5, nil, false, true},
		{"launchctl missing", -1, errors.New("exec: not found"), false, true},
	} {
		f := &fake{out: "Bad request.\nCould not find service\n", status: c.status, err: c.err}
		_, loaded, err := Lookup(context.Background(), f.run, 501)
		if loaded != c.loaded || (err != nil) != c.fails {
			t.Errorf("%s: Lookup = %v, %v", c.name, loaded, err)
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

// launchctl print of the definition file and of an SMAppService job of
// earlier versions (trimmed real output); nested keys do not count.
func TestLookupReadsPathAndProgram(t *testing.T) {
	for _, c := range []struct {
		name, out string
		want      Service
	}{
		{"definition file", "gui/501/com.agentrelay.agent = {\n\tactive count = 1\n\tpath = /Users/u/Library/LaunchAgents/com.agentrelay.agent.plist\n\ttype = LaunchAgent\n\tstate = running\n\n\tprogram = /Applications/AgentRelay.app/Contents/MacOS/agentrelay\n\targuments = {\n\t\t/Applications/AgentRelay.app/Contents/MacOS/agentrelay\n\t\tserve\n\t}\n\tendpoints = {\n\t\tpath = /elsewhere\n\t}\n}\n",
			Service{Path: "/Users/u/Library/LaunchAgents/com.agentrelay.agent.plist", Program: "/Applications/AgentRelay.app/Contents/MacOS/agentrelay"}},
		{"SMAppService", "gui/501/com.agentrelay.agent = {\n\tactive count = 1\n\tpath = (submitted by smd.76006)\n\ttype = Submitted\n\tprogram identifier = Contents/MacOS/agentrelay (mode: 2)\n}\n",
			Service{Path: "(submitted by smd.76006)"}},
	} {
		f := &fake{out: c.out}
		s, loaded, err := Lookup(context.Background(), f.run, 501)
		if err != nil || !loaded || s != c.want {
			t.Errorf("%s: Lookup = %+v, %v, %v", c.name, s, loaded, err)
		}
	}
}

func TestBootstrap(t *testing.T) {
	plist := PlistPath("/Users/u")
	if plist != "/Users/u/Library/LaunchAgents/com.agentrelay.agent.plist" {
		t.Fatalf("PlistPath = %s", plist)
	}
	f := &fake{}
	if err := Bootstrap(context.Background(), f.run, 501, plist); err != nil || strings.Join(f.calls, "\n") != "bootstrap gui/501 "+plist {
		t.Errorf("Bootstrap = %v, calls %q", err, f.calls)
	}
	f = &fake{out: "Bootstrap failed: 5: Input/output error\n", status: 5}
	if err := Bootstrap(context.Background(), f.run, 501, plist); err == nil || !strings.Contains(err.Error(), "Input/output error") {
		t.Errorf("refused Bootstrap = %v", err)
	}
}
