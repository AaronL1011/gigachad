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

func (f fakeReader) LastRank(context.Context, string) (string, error) {
	last := ""
	for _, n := range f {
		last = max(last, n.Rank)
	}
	return last, nil
}

func (f fakeReader) FirstRankExcept(_ context.Context, p store.FirstRankExceptParams) (string, error) {
	first := ""
	for _, n := range f {
		if n.ID != p.ID && (first == "" || n.Rank < first) {
			first = n.Rank
		}
	}
	return first, nil
}

func (f fakeReader) RankAfterExcept(_ context.Context, p store.RankAfterExceptParams) (string, error) {
	next := ""
	for _, n := range f {
		if n.ID != p.ID && n.Rank > p.Rank && (next == "" || n.Rank < next) {
			next = n.Rank
		}
	}
	return next, nil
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

func TestCreateGoesLast(t *testing.T) {
	a := id.New()
	cmd, err := run(t, fakeReader{a: {ID: a, Rank: "a3"}}, func(h *handlers) catalog.Handler[CreateNote] { return h.create }, CreateNote{Title: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if e := cmd.Events()[0].Data.(NoteCreated); e.Rank <= "a3" {
		t.Fatalf("rank %q isn't after a3", e.Rank)
	}
}

func TestMoveRanksBetweenNeighbours(t *testing.T) {
	a, b, c := id.New(), id.New(), id.New()
	state := fakeReader{
		a: {ID: a, Rank: "a0", Version: 1},
		b: {ID: b, Rank: "a1", Version: 2},
		c: {ID: c, Rank: "a2", Version: 3},
	}
	move := func(h *handlers) catalog.Handler[MoveNote] { return h.move }

	cmd, err := run(t, state, move, MoveNote{NoteID: c, After: a}) // c between a and b
	if err != nil {
		t.Fatal(err)
	}
	e := cmd.Events()[0].Data.(NoteMoved)
	if e.Rank <= "a0" || e.Rank >= "a1" || cmd.Expectations()[c] != 3 {
		t.Fatalf("moved to %q, expects %v", e.Rank, cmd.Expectations())
	}

	cmd, _ = run(t, state, move, MoveNote{NoteID: c}) // c first
	if e := cmd.Events()[0].Data.(NoteMoved); e.Rank >= "a0" {
		t.Fatalf("first = %q", e.Rank)
	}

	cmd, _ = run(t, state, move, MoveNote{NoteID: b, After: a}) // already there
	if len(cmd.Events()) != 0 {
		t.Fatalf("no-op move emitted %+v", cmd.Events())
	}

	if _, err := run(t, state, move, MoveNote{NoteID: c, After: id.New()}); catalog.AsError(err).Code != catalog.CodeNotFound {
		t.Fatalf("unknown neighbour: %v", err)
	}
}
