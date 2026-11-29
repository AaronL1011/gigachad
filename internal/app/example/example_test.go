package example_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/stream"
)

func TestCreateStreamsToOtherTabs(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	tabA := h.Stream(t, "", "", example.Channel)
	tabB := h.Stream(t, "", "json=1", example.Channel)

	res := h.MustDo(t, "notes.create.v1", map[string]any{"title": "Buy milk"})

	for _, tab := range []*kerneltest.Stream{tabA, tabB} {
		m := tab.Next(t)
		if m.ID != fmt.Sprint(res.Seq) || !strings.Contains(m.Data, `hx-target="#notes"`) || !strings.Contains(m.Data, "Buy milk") {
			t.Fatalf("html message = %+v", m)
		}
	}
	m := tabB.Next(t) // JSON for components
	var env struct {
		Name string `json:"name"`
		Seq  uint64 `json:"seq"`
		Data struct {
			Title string `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(m.Data), &env); err != nil || m.Event != "notes.created.v1" || env.Data.Title != "Buy milk" || env.Seq != res.Seq {
		t.Fatalf("json message = %+v (%v)", m, err)
	}
	tabA.Quiet(t, 50*time.Millisecond)
}

func TestPageSnapshotAndResume(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	h.MustDo(t, "notes.create.v1", map[string]any{"title": "first"})
	second := h.MustDo(t, "notes.create.v1", map[string]any{"title": "second"})

	status, body := h.Page(t, "/example")
	if status != 200 || !strings.Contains(body, "first") || !strings.Contains(body, "second") {
		t.Fatalf("page: %d", status)
	}
	if !strings.Contains(body, fmt.Sprintf("after=%d", second.Seq)) {
		t.Fatal("page must carry its snapshot cursor")
	}

	// Reconnect after missing an event: Last-Event-ID resumes exactly after it.
	third := h.MustDo(t, "notes.create.v1", map[string]any{"title": "third"})
	s := h.Stream(t, fmt.Sprint(second.Seq), "", example.Channel)
	if m := s.Next(t); m.ID != fmt.Sprint(third.Seq) || !strings.Contains(m.Data, "third") {
		t.Fatalf("resume = %+v", m)
	}
	s.Quiet(t, 50*time.Millisecond)
}

func TestResumeAcrossRestartReplaysFromLog(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	a := h.MustDo(t, "notes.create.v1", map[string]any{"title": "before"})
	b := h.MustDo(t, "notes.create.v1", map[string]any{"title": "missed"})
	h.Stop(t)

	h2 := kerneltest.StartIn(t, h.Dir, example.Module()) // empty ring, projections intact
	s := h2.Stream(t, fmt.Sprint(a.Seq), "", example.Channel)
	if m := s.Next(t); m.ID != fmt.Sprint(b.Seq) || !strings.Contains(m.Data, "missed") {
		t.Fatalf("replay = %+v", m)
	}
	c := h2.MustDo(t, "notes.create.v1", map[string]any{"title": "after"})
	if m := s.Next(t); m.ID != fmt.Sprint(c.Seq) {
		t.Fatalf("live after replay = %+v", m)
	}
}

func TestFutureCursorResets(t *testing.T) {
	stream.AheadTimeout = 100 * time.Millisecond
	h := kerneltest.Start(t, example.Module())
	s := h.Stream(t, "999", "", example.Channel)
	m := s.NextEvent(t)
	if m.Event != "stream.reset" {
		t.Fatalf("want reset, got %+v", m)
	}
}

func TestIdempotentRetry(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	key := id.New().String()
	first := h.Do(t, "notes.create.v1", map[string]any{"title": "once"}, key)
	again := h.Do(t, "notes.create.v1", map[string]any{"title": "once"}, key)
	if first.Status != 200 || again.Status != 200 || !again.Duplicate || again.Seq != first.Seq {
		t.Fatalf("first=%+v again=%+v", first, again)
	}
	if _, body := h.Page(t, "/example"); strings.Count(body, `class="note card`) != 1 {
		t.Fatal("want exactly one note")
	}
}

func TestConcurrentWritersConverge(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	n := id.New()
	h.MustDo(t, "notes.create.v1", map[string]any{"note_id": n, "title": "v0"})

	// Many writers race on one aggregate: optimistic concurrency detects every
	// conflict, the dispatcher retries on fresh state, and none is lost or doubled.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			r := h.Do(t, "notes.rename.v1", map[string]any{"note_id": n, "title": fmt.Sprintf("v%d", i+1)})
			if r.Status != 200 {
				t.Errorf("rename %d: %d %s", i, r.Status, r.Error)
			}
		})
	}
	wg.Wait()
	_, body := h.Page(t, "/example")
	if strings.Count(body, `class="note card`) != 1 {
		t.Fatal("want one note")
	}
}

func TestClearDoneIsOneAtomicBatch(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	ids := []id.ID{id.New(), id.New(), id.New()}
	for i, n := range ids {
		h.MustDo(t, "notes.create.v1", map[string]any{"note_id": n, "title": fmt.Sprint("n", i)})
	}
	h.MustDo(t, "notes.set_done.v1", map[string]any{"note_id": ids[0], "done": true})
	before := h.MustDo(t, "notes.set_done.v1", map[string]any{"note_id": ids[2], "done": true})

	s := h.Stream(t, "", "", example.Channel)
	res := h.MustDo(t, "notes.clear_done.v1", map[string]any{})
	if res.Seq != before.Seq+2 {
		t.Fatalf("want two contiguous events, seq %d after %d", res.Seq, before.Seq)
	}
	for _, want := range []id.ID{ids[0], ids[2]} {
		if m := s.Next(t); !strings.Contains(m.Data, `hx-swap="delete"`) || !strings.Contains(m.Data, want.String()) {
			t.Fatalf("delete partial = %+v", m)
		}
	}
	_, body := h.Page(t, "/example")
	if strings.Contains(body, ids[0].String()) || !strings.Contains(body, ids[1].String()) || strings.Contains(body, ids[2].String()) {
		t.Fatal("wrong notes remain")
	}
}

func TestPlainFormPostRedirects(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	resp := h.Form(t, "notes.create.v1", url.Values{"title": {"no js"}, "_next": {"/example"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/example" {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Read-your-writes: the page we're redirected to already shows the note.
	if _, body := h.Page(t, "/example"); !strings.Contains(body, "no js") {
		t.Fatal("redirected page is missing the write")
	}
	// Open redirects are refused.
	resp = h.Form(t, "notes.create.v1", url.Values{"title": {"x"}, "_next": {"//evil.example"}})
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("open redirect: %s", loc)
	}
}

func TestHTMXErrorsAreFragments(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	resp := h.Form(t, "notes.create.v1", url.Values{"title": {""}}, "HX-Request", "true")
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("got %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp = h.Form(t, "notes.create.v1", url.Values{"title": {"ok"}}, "HX-Request", "true")
	if resp.StatusCode != http.StatusOK || resp.ContentLength != 0 {
		t.Fatalf("htmx success should be an empty 200, got %d/%d", resp.StatusCode, resp.ContentLength)
	}
	resp = h.Form(t, "notes.create.v1", url.Values{"title": {"x"}, "bogus": {"1"}}, "HX-Request", "true")
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("unknown form field: %d", resp.StatusCode)
	}
}

func TestUnknownActionAndChannel(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	if r := h.Do(t, "nope.do.v1", map[string]any{}); r.Status != 404 {
		t.Fatalf("unknown action: %d", r.Status)
	}
	if status, _ := h.Page(t, "/stream?ch=nope"); status != 400 {
		t.Fatalf("unknown channel: %d", status)
	}
}

func TestErrorAndSuccessToasts(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	resp := h.Form(t, "notes.create.v1", url.Values{"title": {""}}, "HX-Request", "true")
	body := readAll(t, resp)
	if !strings.Contains(body, `hx-target="#toasts"`) || !strings.Contains(body, `data-field="title"`) {
		t.Fatalf("error toast = %s", body)
	}
	// catalog.Success: htmx gets a toast, a plain form a flash on the next page.
	resp = h.Form(t, "notes.clear_done.v1", url.Values{}, "HX-Request", "true")
	if body := readAll(t, resp); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Cleared done notes") {
		t.Fatalf("success toast: %d %s", resp.StatusCode, body)
	}
	c := h.NewClient()
	resp = c.Form(t, "notes.clear_done.v1", url.Values{"_next": {"/example"}})
	_ = resp.Body.Close()
	if _, page := c.Page(t, "/example"); !strings.Contains(page, `class="toast" data-kind="success"`) {
		t.Fatal("no flash after the redirect")
	}
	if _, page := c.Page(t, "/example"); strings.Contains(page, "Cleared done notes") {
		t.Fatal("flash shown twice")
	}
}

func TestMoveReordersEveryTab(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	var ids []id.ID
	for _, title := range []string{"one", "two", "three"} {
		n := id.New()
		h.MustDo(t, "notes.create.v1", map[string]any{"note_id": n, "title": title})
		ids = append(ids, n)
	}
	s := h.Stream(t, "", "", example.Channel)
	h.MustDo(t, "notes.move.v1", map[string]any{"note_id": ids[2]}) // three first
	h.MustDo(t, "notes.move.v1", map[string]any{"note_id": ids[0], "after": ids[1]})
	m := s.Next(t)
	if !strings.Contains(m.Data, `hx-swap="innerMorph"`) {
		t.Fatalf("move partial = %s", m.Data)
	}
	s.Next(t)
	_, body := h.Page(t, "/example")
	i3, i2, i1 := strings.Index(body, `value="three"`), strings.Index(body, `value="two"`), strings.Index(body, `value="one"`)
	if i3 < 0 || i3 > i2 || i2 > i1 { // three, two, one
		t.Fatalf("order wrong: three@%d two@%d one@%d", i3, i2, i1)
	}
}

func TestSearchAndHistory(t *testing.T) {
	h := kerneltest.Start(t, example.Module())
	n := id.New()
	h.MustDo(t, "notes.create.v1", map[string]any{"note_id": n, "title": "Quarterly plan"})
	h.MustDo(t, "notes.rename.v1", map[string]any{"note_id": n, "title": "Quarterly plan v2"})

	if _, body := h.Page(t, "/_search?q=quart"); !strings.Contains(body, "Quarterly plan v2") || !strings.Contains(body, "#note-"+n.String()) {
		t.Fatalf("search = %s", body)
	}
	if _, body := h.Page(t, "/_search?q=zz"); strings.Contains(body, "<li") {
		t.Fatalf("search matched nothing, got %s", body)
	}

	resp := h.Client().Get(t, "/example/notes/"+n.String()+"/history", "HX-Request", "true")
	body := readAll(t, resp)
	if !strings.Contains(body, "<dialog") || !strings.Contains(body, "data-open") ||
		!strings.Contains(body, "renamed it to “Quarterly plan v2”") || !strings.Contains(body, "created it") {
		t.Fatalf("history dialog = %s", body)
	}
	if strings.Contains(body, "<html") {
		t.Fatal("htmx gets the dialog only")
	}
	if code, page := h.Page(t, "/example/notes/"+n.String()+"/history"); code != 200 || !strings.Contains(page, "<html") {
		t.Fatalf("no-JS history page: %d", code)
	}
	if code, _ := h.Page(t, "/example/notes/"+id.New().String()+"/history"); code != 404 {
		t.Fatalf("unknown note: %d", code)
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
