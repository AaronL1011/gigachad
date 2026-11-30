package app_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/aaronl1011/bootstrap-template/internal/app"
	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/modules/auth/authtest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/blob"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
)

// With the whole app: a file attached in one workspace is served to its members
// only. Another workspace that uploads the same bytes gets its own copy, and a
// viewer can look but not upload.
func TestFilesStayInTheirWorkspace(t *testing.T) {
	h := kerneltest.Start(t, example.With(app.Modules())...)
	alice, vic, carol := h.NewClient(), h.NewClient(), h.NewClient()
	authtest.SignIn(t, alice, "alice@example.com")
	authtest.SignIn(t, vic, "vic@example.com")
	authtest.SignIn(t, carol, "carol@example.com")
	createWorkspace(t, alice, "Acme")
	createWorkspace(t, carol, "Globex")
	join(t, h, alice, vic, "vic@example.com", "viewer")

	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 64)...)
	note := alice.MustDo(t, "notes.create.v1", map[string]any{"title": "with a picture"})
	resp := alice.Upload(t, "/a/notes.attach.v1", url.Values{"note_id": {note.ActionID}}, []kerneltest.Part{{Field: "file", Name: "pic.png", Body: png}}, "Accept", "application/json")
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("attach: %d %s", resp.StatusCode, b)
	}
	f := blob.File{Hash: hashOf(png), Name: "pic.png"}

	if r := alice.Get(t, f.URL()); r.StatusCode != http.StatusOK {
		t.Fatalf("owner: %d", r.StatusCode)
	}
	if r := vic.Get(t, f.URL()); r.StatusCode != http.StatusOK {
		t.Fatalf("viewer: %d", r.StatusCode)
	}
	for who, c := range map[string]*kerneltest.Client{"another workspace": carol, "a visitor": h.NewClient()} {
		if r := c.Get(t, f.URL()); r.StatusCode != http.StatusNotFound {
			t.Errorf("%s got %d", who, r.StatusCode)
		}
	}
	if r := vic.Upload(t, "/files", nil, []kerneltest.Part{{Field: "file", Name: "pic.png", Body: png}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("viewer upload: %d", r.StatusCode)
	}
	if r := vic.Upload(t, "/a/notes.attach.v1", url.Values{"note_id": {note.ActionID}}, []kerneltest.Part{{Field: "file", Name: "pic.png", Body: png}}, "Accept", "application/json"); r.StatusCode != http.StatusForbidden {
		t.Errorf("viewer attach: %d", r.StatusCode)
	}
	// Globex can't attach Acme's file by naming it, even knowing its hash.
	carolNote := carol.MustDo(t, "notes.create.v1", map[string]any{"title": "mine"})
	if r := carol.Do(t, "notes.attach.v1", map[string]any{"note_id": carolNote.ActionID, "file": f}); r.Status != http.StatusUnprocessableEntity {
		t.Errorf("cross-workspace attach: %d %s", r.Status, r.Error)
	}
	// Uploading the same bytes gives Globex its own copy.
	r := carol.Upload(t, "/files", nil, []kerneltest.Part{{Field: "file", Name: "same.png", Body: png}})
	var got []blob.File
	_ = json.NewDecoder(r.Body).Decode(&got)
	if len(got) != 1 || got[0].Hash != f.Hash {
		t.Fatalf("upload: %v", got)
	}
	carol.MustDo(t, "notes.attach.v1", map[string]any{"note_id": carolNote.ActionID, "file": got[0]})
	if r := carol.Get(t, f.URL()); r.StatusCode != http.StatusOK {
		t.Errorf("own copy: %d", r.StatusCode)
	}
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
