package attachments

import (
	"os"
	"path/filepath"
	"testing"
)

// Files the console uploaded are staged like a message's: the same
// manifest, so Receive moves them into the inbox; one over the limit is
// refused.
func TestStageLocal(t *testing.T) {
	e := newTenv(t)
	st := e.svc.StageLocal([]LocalFile{{Name: "截图.png", Kind: "image", Data: []byte("\x89PNG")}, {Name: "huge.zip", Kind: "file", Data: make([]byte, LarkFileMax+1)}})
	m, err := decode(st.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Files) != 2 || m.Files[0].Staged == "" || m.Files[0].SHA256 == "" || m.Files[1].Refused != ReasonTooLarge || len(st.Refused) != 1 {
		t.Fatalf("manifest %+v refused %+v", m, st.Refused)
	}
	b, err := os.ReadFile(filepath.Join(e.svc.stagingPath(m.Staging), m.Files[0].Staged))
	if err != nil || string(b) != "\x89PNG" {
		t.Fatalf("staged %q %v", b, err)
	}
	if st := e.svc.StageLocal(nil); st.Manifest != "" {
		t.Fatalf("no files: %+v", st)
	}
}
