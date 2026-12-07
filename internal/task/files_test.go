package task

import (
	"reflect"
	"testing"
)

// Guard (design「工作区」文件清单: 同一路径多次改动合并为一条，这一轮里先新建
// 后删除的不列): the merge keeps one entry per path in first-seen order.
func TestMergeFiles(t *testing.T) {
	f := func(p, c string) FileChange { return FileChange{Path: p, Change: c} }
	for _, c := range []struct {
		name          string
		have, changes []FileChange
		want          []FileChange
	}{
		{"new", nil, []FileChange{f("a", FileAdded), f("b", FileModified)}, []FileChange{f("a", FileAdded), f("b", FileModified)}},
		{"added then modified", []FileChange{f("a", FileAdded)}, []FileChange{f("a", FileModified)}, []FileChange{f("a", FileAdded)}},
		{"added then deleted", []FileChange{f("a", FileAdded), f("b", FileModified)}, []FileChange{f("a", FileDeleted)}, []FileChange{f("b", FileModified)}},
		{"added deleted added", nil, []FileChange{f("a", FileAdded), f("a", FileDeleted), f("a", FileAdded)}, []FileChange{f("a", FileAdded)}},
		{"added deleted modified", nil, []FileChange{f("a", FileAdded), f("a", FileDeleted), f("a", FileModified)}, []FileChange{f("a", FileAdded)}},
		{"modified then deleted", []FileChange{f("a", FileModified)}, []FileChange{f("a", FileDeleted)}, []FileChange{f("a", FileDeleted)}},
		{"deleted then added", []FileChange{f("a", FileDeleted)}, []FileChange{f("a", FileAdded)}, []FileChange{f("a", FileModified)}},
		{"order kept", []FileChange{f("z", FileModified)}, []FileChange{f("a", FileAdded), f("z", FileModified)}, []FileChange{f("z", FileModified), f("a", FileAdded)}},
	} {
		have := append([]FileChange(nil), c.have...)
		if got := mergeFiles(have, c.changes); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The list is stored on the round and read back with it; a round of
// another task is not touched.
func TestAddRoundFiles(t *testing.T) {
	e := newEnv(t)
	a := e.submit(t, MessageInput{BindingID: larkKiro, ForceNew: true})
	b := e.submit(t, MessageInput{BindingID: larkKiro, ForceNew: true})
	if err := e.s.AddRoundFiles(e.ctx, a.RoundID, []FileChange{{"a.txt", FileAdded}}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.AddRoundFiles(e.ctx, a.RoundID, []FileChange{{"a.txt", FileModified}, {"src/x.go", FileModified}}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.AddRoundFiles(e.ctx, b.RoundID, []FileChange{{"b.txt", FileAdded}}); err != nil {
		t.Fatal(err)
	}
	ra, err := e.s.Round(e.ctx, a.RoundID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []FileChange{{"a.txt", FileAdded}, {"src/x.go", FileModified}}; !reflect.DeepEqual(ra.Files, want) {
		t.Errorf("round a files %v, want %v", ra.Files, want)
	}
	rb, _ := e.s.Round(e.ctx, b.RoundID)
	if want := []FileChange{{"b.txt", FileAdded}}; !reflect.DeepEqual(rb.Files, want) {
		t.Errorf("round b files %v, want %v", rb.Files, want)
	}
}
