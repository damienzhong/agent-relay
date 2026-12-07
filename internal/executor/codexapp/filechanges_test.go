package codexapp

import (
	"reflect"
	"testing"

	"agentrelay/internal/executor"
)

// fileChange items become the round's file list (design「工作区」文件清单).
func TestFileChanges(t *testing.T) {
	mv := "/w/new.go"
	var cs []fileChange
	for _, c := range []struct{ path, typ string }{{"/w/a.go", "add"}, {"/w/b.go", "delete"}, {"/w/c.go", "update"}, {"/w/old.go", "update"}} {
		var fc fileChange
		fc.Path, fc.Kind.Type = c.path, c.typ
		cs = append(cs, fc)
	}
	cs[3].Kind.MovePath = &mv
	req := fileChangeRequest(fileChangeParams{ItemID: "i"}, cs, "/w")
	want := []executor.FileChange{{Path: "/w/a.go", Change: "added"}, {Path: "/w/b.go", Change: "deleted"},
		{Path: "/w/c.go", Change: "modified"}, {Path: "/w/old.go", Change: "deleted"}, {Path: "/w/new.go", Change: "added"}}
	if !reflect.DeepEqual(req.Changes, want) {
		t.Errorf("changes %+v\nwant %+v", req.Changes, want)
	}
	root := "/elsewhere"
	if grant := fileChangeRequest(fileChangeParams{GrantRoot: &root}, cs, "/w"); grant.Changes != nil {
		t.Errorf("a grantRoot request reported changes: %+v", grant.Changes)
	}
}
