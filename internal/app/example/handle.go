package example

import (
	"context"
	"database/sql"
	"errors"

	"github.com/aaronl1011/bootstrap-template/internal/app/example/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/rank"
)

// Handlers decide. They read the projection, declare the version they decided on,
// and emit events. If another writer got there first, the dispatcher re-runs them on
// fresh state.

// reader is the read side handlers need (an interface, so tests can fake it).
type reader interface {
	GetNote(ctx context.Context, arg store.GetNoteParams) (store.GetNoteRow, error)
	ListDoneNotes(ctx context.Context, tenant string) ([]store.ListDoneNotesRow, error)
	LastRank(ctx context.Context, tenant string) (string, error)
	FirstRankExcept(ctx context.Context, arg store.FirstRankExceptParams) (string, error)
	RankAfterExcept(ctx context.Context, arg store.RankAfterExceptParams) (string, error)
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

// move ranks the note between its new neighbours. Two notes created at once can
// share a rank (ties sort by ID); a note moved after one of them then goes after
// both, which is the nearest order a rank can express.
func (h *handlers) move(ctx context.Context, c *catalog.Cmd, a MoveNote) error {
	n, err := h.get(ctx, c, a.NoteID)
	if err != nil {
		return err
	}
	var lo, hi string
	if a.After.IsZero() {
		if hi, err = h.q.FirstRankExcept(ctx, store.FirstRankExceptParams{Tenant: c.Tenant, ID: n.ID}); err != nil {
			return err
		}
	} else {
		prev, err := h.get(ctx, c, a.After)
		if err != nil {
			return err
		}
		lo = prev.Rank
		if hi, err = h.q.RankAfterExcept(ctx, store.RankAfterExceptParams{Tenant: c.Tenant, Rank: lo, ID: n.ID}); err != nil {
			return err
		}
	}
	if (lo == "" || n.Rank > lo) && (hi == "" || (n.Rank != "" && n.Rank < hi)) {
		return nil // already there
	}
	r, err := rank.Between(lo, hi)
	if err != nil {
		return err
	}
	c.Expect(n.ID, uint64(n.Version))
	c.Emit(n.ID, NoteMoved{NoteID: n.ID, Rank: r})
	return nil
}

func (h *handlers) rename(ctx context.Context, c *catalog.Cmd, a RenameNote) error {
	n, err := h.get(ctx, c, a.NoteID)
	if err != nil {
		return err
	}
	if n.Title == a.Title {
		return nil // no change, no event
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
	if n.Done == a.Done {
		return nil
	}
	c.Expect(n.ID, uint64(n.Version))
	c.Emit(n.ID, NoteDoneSet{NoteID: n.ID, Done: a.Done})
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
