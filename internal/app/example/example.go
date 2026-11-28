// Package example is the template's reference module: a tiny shared notes list that
// exercises every platform mechanism end to end. It covers typed actions and
// events, deciders with optimistic concurrency, an atomic multi-event commit, a
// SQLite projection with sqlc queries, live stream partials, and progressive
// enhancement.
//
// Everything is scoped to the caller's tenant: rows, subjects and streams. Viewers
// see the list but not the controls (CSS, via data-write), and the action policies
// refuse their writes regardless.
//
// Copy it to start a module, or delete the folder and its line in internal/app/app.go.
package example

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"
	"net/http"

	"github.com/a-h/templ"

	"github.com/aaronl1011/bootstrap-template/internal/app/example/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
	"github.com/aaronl1011/bootstrap-template/internal/platform/stream"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module wires the example into the kernel.
func Module() kernel.Module {
	return kernel.ModuleFunc{ID: "example", Fn: func(k *kernel.Kernel) error {
		sub, _ := fs.Sub(migrations, "migrations")
		k.DB.Migrations("example", sub)

		reads := store.New(k.DB.R)
		register(k.Catalog, &handlers{q: reads})
		project(k.Projector)
		live(k.Stream, reads)

		k.Handle("GET /example", k.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { page(w, r, k) })))
		return nil
	}}
}

func page(w http.ResponseWriter, r *http.Request, k *kernel.Kernel) {
	who, _ := identity.From(r.Context())
	var notes []store.ListNotesRow
	var cursor uint64
	// One snapshot gives both the rows and the log position they reflect.
	err := k.DB.Read(r.Context(), func(tx *sql.Tx) error {
		var err error
		if notes, err = store.New(tx).ListNotes(r.Context(), who.Tenant); err != nil {
			return err
		}
		cursor, err = projection.Cursor(r.Context(), tx)
		return err
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.Render(w, r, http.StatusOK, Page(notes, cursor))
}

// live renders events as stream partials. Rows are read back from the projection
// (already committed when the hub renders), so every partial shows current state.
func live(h *stream.Hub, q *store.Queries) {
	row := func(ctx context.Context, m catalog.Meta, view func(store.ListNotesRow) templ.Component) templ.Component {
		n, err := q.GetNote(ctx, store.GetNoteParams{Tenant: m.Tenant, ID: m.Aggregate})
		if err != nil {
			return nil // deleted since; a later event says so
		}
		return view(store.ListNotesRow(n))
	}
	stream.On(h, Channel, func(ctx context.Context, e catalog.Event[NoteCreated]) templ.Component {
		return row(ctx, e.Meta, appended)
	})
	stream.On(h, Channel, func(ctx context.Context, e catalog.Event[NoteRenamed]) templ.Component {
		return row(ctx, e.Meta, morphed)
	})
	stream.On(h, Channel, func(ctx context.Context, e catalog.Event[NoteDoneSet]) templ.Component {
		return row(ctx, e.Meta, morphed)
	})
	stream.On(h, Channel, func(_ context.Context, e catalog.Event[NoteDeleted]) templ.Component {
		return removed(e.Data.NoteID.String())
	})
}

func rowID(noteID string) string { return "note-" + noteID }

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
