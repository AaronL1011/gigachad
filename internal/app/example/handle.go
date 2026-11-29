package example

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/aaronl1011/bootstrap-template/internal/app/example/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/rank"
)

// Handlers decide. They read the projection, declare the version they decided on,
// and emit events. If another writer got there first, the dispatcher re-runs them on
// fresh state.
//
// Rename, done and move can be queued offline and arrive late, so each merges by
// last-writer-wins per field: a change older than the field's last write is a
// no-op (c.Newer). Deletes always win; a late change to a deleted note is refused.

// reader is the read side handlers need (an interface, so tests can fake it).
type reader interface {
	GetNote(ctx context.Context, arg store.GetNoteParams) (store.GetNoteRow, error)
	ListDoneNotes(ctx context.Context, tenant string) ([]store.ListDoneNotesRow, error)
	ListNotes(ctx context.Context, tenant string) ([]store.ListNotesRow, error)
	LastRank(ctx context.Context, tenant string) (string, error)
}

type handlers struct{ q reader }

func (h *handlers) create(ctx context.Context, c *catalog.Cmd, a CreateNote) error {
	noteID := a.NoteID
	if noteID.IsZero() {
		noteID = c.ActionID // deterministic: a retried action yields the same note
	}
	last, err := h.q.LastRank(ctx, c.Tenant)
	if err != nil {
		return err
	}
	r, err := rank.After(last) // new notes go last
	if err != nil {
		return err
	}
	c.ExpectNew(noteID)
	c.Emit(noteID, NoteCreated{NoteID: noteID, Title: a.Title, Rank: r})
	return nil
}

// move puts the note at its new place in the list as shown (rank, then ID) and
// gives it a rank between its new neighbours. Ranks that can't order the result
// are repaired on the way: empty ones (notes from before ranks existed) and ties
// (two notes created at once). Usually that's one event; a repair adds one per
// note it re-ranks, in the same atomic commit.
func (h *handlers) move(ctx context.Context, c *catalog.Cmd, a MoveNote) error {
	rows, err := h.q.ListNotes(ctx, c.Tenant)
	if err != nil {
		return err
	}
	from := slices.IndexFunc(rows, func(n store.ListNotesRow) bool { return n.ID == a.NoteID })
	if from < 0 {
		return catalog.NotFound("note not found")
	}
	moved := rows[from]
	if !c.Newer(moved.RankClock) {
		return nil // moved again since this was decided; the later move stands
	}
	order := slices.Delete(slices.Clone(rows), from, from+1)
	at := 0
	if !a.After.IsZero() {
		prev := slices.IndexFunc(order, func(n store.ListNotesRow) bool { return n.ID == a.After })
		if prev < 0 {
			return catalog.NotFound("the note to move after wasn't found")
		}
		at = prev + 1
	}
	if at == from {
		return nil // already there
	}
	order = slices.Insert(order, at, moved)

	// Walk the new order keeping every rank that still sorts after the previous
	// one, and re-rank the rest (always the moved note). Past the moved note, the
	// first kept rank means the remainder is in order already.
	usable := func(r, prev string) bool { return r != "" && rank.Validate(r) == nil && r > prev }
	prev := ""
	for k, n := range order {
		if k != at && usable(n.Rank, prev) {
			prev = n.Rank
			if k > at {
				break
			}
			continue
		}
		// Fit between prev and the next rank that can stay, so a repair touches
		// only the notes that need it.
		hi := ""
		for j := k + 1; j < len(order); j++ {
			if j != at && usable(order[j].Rank, prev) {
				hi = order[j].Rank
				break
			}
		}
		r, err := rank.Between(prev, hi)
		if err != nil {
			return err
		}
		c.Expect(n.ID, uint64(n.Version))
		c.Emit(n.ID, NoteMoved{NoteID: n.ID, Rank: r})
		prev = r
	}
	return nil
}

func (h *handlers) rename(ctx context.Context, c *catalog.Cmd, a RenameNote) error {
	n, err := h.get(ctx, c, a.NoteID)
	if err != nil {
		return err
	}
	if n.Title == a.Title || !c.Newer(n.TitleClock) {
		return nil // no change, or renamed later by someone else
	}
	c.Expect(n.ID, uint64(n.Version))
	c.Emit(n.ID, NoteRenamed{NoteID: n.ID, Title: a.Title})
	return nil
}

func (h *handlers) setDone(ctx context.Context, c *catalog.Cmd, a SetNoteDone) error {
	n, err := h.get(ctx, c, a.NoteID)
	if err != nil {
		return err
	}
	if n.Done == a.Done || !c.Newer(n.DoneClock) {
		return nil
	}
	c.Expect(n.ID, uint64(n.Version))
	c.Emit(n.ID, NoteDoneSet{NoteID: n.ID, Done: a.Done})
	return nil
}

func (h *handlers) attach(ctx context.Context, c *catalog.Cmd, a AttachFile) error {
	n, err := h.get(ctx, c, a.NoteID)
	if err != nil {
		return err
	}
	if attachment(n.Attachment) == a.File {
		return nil
	}
	c.Expect(n.ID, uint64(n.Version))
	c.Emit(n.ID, NoteAttached{NoteID: n.ID, File: a.File})
	return nil
}

func (h *handlers) delete(ctx context.Context, c *catalog.Cmd, a DeleteNote) error {
	n, err := h.get(ctx, c, a.NoteID)
	if err != nil {
		return err
	}
	c.Expect(n.ID, uint64(n.Version))
	c.Emit(n.ID, NoteDeleted{NoteID: n.ID})
	return nil
}

func (h *handlers) clearDone(ctx context.Context, c *catalog.Cmd, _ ClearDone) error {
	done, err := h.q.ListDoneNotes(ctx, c.Tenant)
	if err != nil {
		return err
	}
	for _, n := range done { // one atomic batch: all are deleted, or none
		c.Expect(n.ID, uint64(n.Version))
		c.Emit(n.ID, NoteDeleted{NoteID: n.ID})
	}
	return nil
}

func (h *handlers) get(ctx context.Context, c *catalog.Cmd, noteID id.ID) (store.GetNoteRow, error) {
	n, err := h.q.GetNote(ctx, store.GetNoteParams{Tenant: c.Tenant, ID: noteID})
	if errors.Is(err, sql.ErrNoRows) {
		return n, catalog.NotFound("note not found")
	}
	return n, err
}
