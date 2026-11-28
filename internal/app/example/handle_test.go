package example

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/app/example/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
)

// Deciders are plain functions: given state, when an action runs, then these events
// are emitted under these expectations. No database, no bus.

type fakeReader map[id.ID]store.GetNoteRow

func (f fakeReader) GetNote(_ context.Context, p store.GetNoteParams) (store.GetNoteRow, error) {
	n, ok := f[p.ID]
	if !ok {
		return n, sql.ErrNoRows
	}
	return n, nil
}

func (f fakeReader) ListDoneNotes(context.Context, string) ([]store.ListDoneNotesRow, error) {
	var out []store.ListDoneNotesRow
	for _, n := range f {
		if n.Done {
			out = append(out, store.ListDoneNotesRow{ID: n.ID, Version: n.Version})
		}
	}
	return out, nil
}

func run[A any](t *testing.T, state fakeReader, fn func(*handlers) catalog.Handler[A], a A) (*catalog.Cmd, error) {
	t.Helper()
	c := catalog.New()
	h := &handlers{q: state}
	register(c, h)
	cmd := catalog.NewCmd(c, id.New(), "test", identity.Principal{Actor: "tester", Tenant: "t1", Role: identity.Member}, time.Now())
	err := fn(h)(t.Context(), cmd, a)
	if err == nil {
		err = cmd.Err()
	}
	return cmd, err
}

func TestCreateDefaultsIDToAction(t *testing.T) {
	cmd, err := run(t, fakeReader{}, func(h *handlers) catalog.Handler[CreateNote] { return h.create }, CreateNote{Title: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	evs := cmd.Events()
	if len(evs) != 1 || evs[0].Aggregate != cmd.ActionID {
		t.Fatalf("events = %+v", evs)
	}
	if v, ok := cmd.Expectations()[cmd.ActionID]; !ok || v != 0 {
		t.Fatalf("want ExpectNew, got %v", cmd.Expectations())
	}
}

func TestRenameExpectsCurrentVersion(t *testing.T) {
	n := id.New()
	state := fakeReader{n: {ID: n, Title: "old", Version: 7}}
	cmd, err := run(t, state, func(h *handlers) catalog.Handler[RenameNote] { return h.rename }, RenameNote{NoteID: n, Title: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Expectations()[n] != 7 {
		t.Fatalf("expect = %v", cmd.Expectations())
	}
	if got := cmd.Events()[0].Data.(NoteRenamed).Title; got != "new" {
		t.Fatalf("title = %q", got)
	}
}

func TestRenameUnchangedEmitsNothing(t *testing.T) {
	n := id.New()
	state := fakeReader{n: {ID: n, Title: "same", Version: 3}}
	cmd, err := run(t, state, func(h *handlers) catalog.Handler[RenameNote] { return h.rename }, RenameNote{NoteID: n, Title: "same"})
	if err != nil || len(cmd.Events()) != 0 {
		t.Fatalf("err=%v events=%v", err, cmd.Events())
	}
}

func TestMissingNoteIsNotFound(t *testing.T) {
	_, err := run(t, fakeReader{}, func(h *handlers) catalog.Handler[DeleteNote] { return h.delete }, DeleteNote{NoteID: id.New()})
	var e *catalog.Error
	if !errors.As(err, &e) || e.Code != catalog.CodeNotFound {
		t.Fatalf("err = %v", err)
	}
}

func TestClearDoneEmitsOnePerDoneNote(t *testing.T) {
	a, b, c := id.New(), id.New(), id.New()
	state := fakeReader{
		a: {ID: a, Done: true, Version: 1},
		b: {ID: b, Done: false, Version: 2},
		c: {ID: c, Done: true, Version: 3},
	}
	cmd, err := run(t, state, func(h *handlers) catalog.Handler[ClearDone] { return h.clearDone }, ClearDone{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.Events()) != 2 || cmd.Expectations()[a] != 1 || cmd.Expectations()[c] != 3 {
		t.Fatalf("events=%v expects=%v", cmd.Events(), cmd.Expectations())
	}
}

func TestValidation(t *testing.T) {
	c := catalog.New()
	register(c, &handlers{q: fakeReader{}})
	def, _ := c.LookupAction("notes.create.v1")
	for _, payload := range []string{`{"title":""}`, `{"title":"` + string(make([]byte, 201)) + `"}`, `{"nope":1}`, `[]`} {
		if _, err := def.Decode([]byte(payload)); err == nil {
			t.Errorf("%s: want error", payload)
		}
	}
	if _, err := def.Decode([]byte(`{"title":"ok"}`)); err != nil {
		t.Fatal(err)
	}
}
