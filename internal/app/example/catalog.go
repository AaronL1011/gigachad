package example

import (
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
)

// The module's wire contract. Changing a message's shape means adding a .v2 beside it.

// ---- Actions (requests to change) ----

// CreateNote adds a note. NoteID is optional, and it defaults to the action ID, so
// a client that wants to reference the note before the server answers (offline,
// optimistic UI) can choose the ID up front.
type CreateNote struct {
	NoteID id.ID  `json:"note_id,omitzero" doc:"Client-chosen UUIDv7; defaults to the action ID"`
	Title  string `json:"title" doc:"What the note says (1–200 characters)"`
}

func (a CreateNote) Validate() error {
	var c catalog.Check
	c.Required("title", a.Title)
	c.MaxLen("title", a.Title, 200)
	return c.Err()
}

// RenameNote changes a note's title.
type RenameNote struct {
	NoteID id.ID  `json:"note_id" doc:"Which note: its ID, from finding it"`
	Title  string `json:"title" doc:"New title (1–200 characters)"`
}

func (a RenameNote) Validate() error {
	var c catalog.Check
	c.ID("note_id", a.NoteID)
	c.Required("title", a.Title)
	c.MaxLen("title", a.Title, 200)
	return c.Err()
}

// SetNoteDone marks a note done or not done. It's a value, not a toggle, so repeats
// and offline replays are harmless.
type SetNoteDone struct {
	NoteID id.ID `json:"note_id" doc:"Which note: its ID, from finding it"`
	Done   bool  `json:"done"`
}

func (a SetNoteDone) Validate() error {
	var c catalog.Check
	c.ID("note_id", a.NoteID)
	return c.Err()
}

// DeleteNote removes a note.
type DeleteNote struct {
	NoteID id.ID `json:"note_id" doc:"Which note: its ID, from finding it"`
}

func (a DeleteNote) Validate() error {
	var c catalog.Check
	c.ID("note_id", a.NoteID)
	return c.Err()
}

// ClearDone deletes every done note in one atomic commit.
type ClearDone struct{}

// MoveNote puts a note right after another one (After), or first (After empty).
// Naming the neighbour rather than an index keeps concurrent moves meaningful.
type MoveNote struct {
	NoteID id.ID `json:"note_id" doc:"Which note: its ID, from finding it"`
	After  id.ID `json:"after,omitzero" doc:"The ID of the note it should follow; empty for first"`
}

func (a MoveNote) Validate() error {
	var c catalog.Check
	c.ID("note_id", a.NoteID)
	if a.After == a.NoteID {
		c.Add("after", "can't be the note itself")
	}
	return c.Err()
}

// ---- Queries (reads, for agents) ----

// FindNotes lists notes, optionally only those whose title contains Text, or
// only done or not-done ones.
type FindNotes struct {
	Text string `json:"text,omitempty" doc:"Only notes whose title contains this (any case)"`
	Done *bool  `json:"done,omitempty" doc:"Only done (true) or not-done (false) notes"`
}

// NoteInfo is a note as a query returns it, in list order.
type NoteInfo struct {
	NoteID id.ID  `json:"note_id"`
	Title  string `json:"title"`
	Done   bool   `json:"done"`
}

// ShowNotes shows notes to the person (a view): the same filters as FindNotes.
type ShowNotes FindNotes

// ---- Events (facts) ----

type NoteCreated struct {
	NoteID id.ID  `json:"note_id"`
	Title  string `json:"title"`
	Rank   string `json:"rank,omitempty"` // added after v1 shipped: optional, so old events still decode
}

type NoteRenamed struct {
	NoteID id.ID  `json:"note_id"`
	Title  string `json:"title"`
}

type NoteDoneSet struct {
	NoteID id.ID `json:"note_id"`
	Done   bool  `json:"done"`
}

type NoteDeleted struct {
	NoteID id.ID `json:"note_id"`
}

type NoteMoved struct {
	NoteID id.ID  `json:"note_id"`
	Rank   string `json:"rank"`
}

func register(c *catalog.Catalog, h *handlers, q *queries) {
	// Offline: these apply at once in the page and queue while offline (the synced
	// collection "notes" in views.templ). Clear done needs the server: it acts on
	// whatever is done when it runs.
	//
	// Agents: they may add, edit and reorder notes directly; deleting asks the
	// person first (catalog.Confirm).
	direct, confirm := catalog.Agent(catalog.Direct), catalog.Agent(catalog.Confirm)
	catalog.DefineAction(c, "notes.create.v1", h.create, catalog.Doc("Create a note"),
		catalog.Offline(catalog.Insert("notes", "note_id")), direct)
	catalog.DefineAction(c, "notes.rename.v1", h.rename, catalog.Doc("Rename a note"),
		catalog.Offline(catalog.Update("notes", "note_id")), direct)
	catalog.DefineAction(c, "notes.set_done.v1", h.setDone, catalog.Doc("Mark a note done or not done"),
		catalog.Offline(catalog.Update("notes", "note_id")), direct)
	catalog.DefineAction(c, "notes.delete.v1", h.delete, catalog.Doc("Delete a note"),
		catalog.Offline(catalog.Delete("notes", "note_id")), confirm)
	catalog.DefineAction(c, "notes.clear_done.v1", h.clearDone, catalog.Doc("Delete all done notes"),
		catalog.Success("Cleared done notes"), confirm)
	catalog.DefineAction(c, "notes.move.v1", h.move, catalog.Doc("Move a note to just after another one, or to the top"),
		catalog.Offline(catalog.Move("notes", "note_id", "after")), direct)

	catalog.DefineQuery(c, "notes.find.v1", q.find, catalog.Doc("Find notes, with their IDs"), direct)
	catalog.DefineQuery(c, "notes.show.v1", q.show, catalog.Doc("Show notes"), direct)

	catalog.DefineEvent[NoteCreated](c, "notes.created.v1")
	catalog.DefineEvent[NoteRenamed](c, "notes.renamed.v1")
	catalog.DefineEvent[NoteDoneSet](c, "notes.done_set.v1")
	catalog.DefineEvent[NoteDeleted](c, "notes.deleted.v1")
	catalog.DefineEvent[NoteMoved](c, "notes.moved.v1")
}
