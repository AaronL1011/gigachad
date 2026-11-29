package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/a-h/templ"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
	"github.com/aaronl1011/bootstrap-template/internal/platform/stream"
)

// threadView is everything a conversation page shows.
type threadView struct {
	ID      id.ID
	Thread  *store.AgentThread // nil: a new conversation, not started yet
	Entries []entry
	Name    string // the assistant's
}

// entry is a message, or a connected agent's proposal, with its tool calls.
type entry struct {
	Item  store.AgentItem
	Calls []call
}

type call struct {
	store.AgentCall
	Label  string          // what the tool does, for people
	Args   string          // pretty JSON
	Result string          // pretty JSON
	View   templ.Component // a view tool's live rendering
}

func (v threadView) Status() string {
	if v.Thread == nil {
		return StatusIdle
	}
	return v.Thread.Status
}

func (v threadView) Kind() string {
	if v.Thread == nil {
		return KindChat
	}
	return v.Thread.Kind
}

// load reads a thread for who: nothing if it's someone else's.
func (b *battery) load(ctx context.Context, q *store.Queries, who identity.Principal, thread id.ID) (threadView, error) {
	v := threadView{ID: thread, Name: b.o.Name}
	th, err := q.GetThread(ctx, store.GetThreadParams{Tenant: who.Tenant, ID: thread})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return v, nil
	case err != nil:
		return v, err
	case th.Actor != who.Actor:
		return v, catalog.NotFound("no such conversation")
	}
	v.Thread = &th
	items, err := q.ListItems(ctx, store.ListItemsParams{Tenant: who.Tenant, ThreadID: thread})
	if err != nil {
		return v, err
	}
	calls, err := q.ListCalls(ctx, store.ListCallsParams{Tenant: who.Tenant, ThreadID: thread})
	if err != nil {
		return v, err
	}
	at := map[int64]int{}
	for _, it := range items {
		at[it.Seq] = len(v.Entries)
		v.Entries = append(v.Entries, entry{Item: it})
	}
	for _, c := range calls {
		i, ok := at[c.ItemSeq]
		if !ok { // a connected agent's proposal: an entry of its own
			at[c.ItemSeq] = len(v.Entries)
			i = len(v.Entries)
			v.Entries = append(v.Entries, entry{Item: store.AgentItem{Seq: c.ItemSeq, Kind: "proposal"}})
		}
		v.Entries[i].Calls = append(v.Entries[i].Calls, b.call(ctx, who, c))
	}
	slices.SortStableFunc(v.Entries, func(a, b entry) int { return int(a.Item.Seq - b.Item.Seq) })
	return v, nil
}

func (b *battery) call(ctx context.Context, who identity.Principal, c store.AgentCall) call {
	out := call{AgentCall: c, Label: c.Tool, Args: pretty(c.Args), Result: pretty(c.Result)}
	t := b.tb.Lookup(c.Tool)
	if t == nil {
		return out
	}
	if t.Doc != "" {
		out.Label = t.Doc
	}
	if t.View && c.State == CallDone {
		// Views show current data, rendered for the person reading.
		if comp, err := b.tb.Render(ctx, who, t, []byte(c.Args)); err == nil {
			out.View = comp
		}
	}
	return out
}

func pretty(s string) string {
	if s == "" {
		return ""
	}
	var buf bytes.Buffer
	if json.Indent(&buf, []byte(s), "", "  ") != nil {
		return s
	}
	return buf.String()
}

// index lists conversations, with a box to start one.
func (b *battery) index(w http.ResponseWriter, r *http.Request) {
	b.render(w, r, id.New(), true)
}

func (b *battery) thread(w http.ResponseWriter, r *http.Request) {
	tid, err := id.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b.render(w, r, tid, false)
}

func (b *battery) render(w http.ResponseWriter, r *http.Request, tid id.ID, fresh bool) {
	who, _ := identity.From(r.Context())
	var v threadView
	var threads []store.AgentThread
	var cursor uint64
	err := b.k.DB.Read(r.Context(), func(tx *sql.Tx) error {
		q := store.New(tx)
		var err error
		if v, err = b.load(r.Context(), q, who, tid); err != nil {
			return err
		}
		if threads, err = q.ListThreads(r.Context(), store.ListThreadsParams{Tenant: who.Tenant, Actor: who.Actor}); err != nil {
			return err
		}
		cursor, err = projection.Cursor(r.Context(), tx)
		return err
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	p := page{View: v, Threads: threads, Cursor: cursor, Fresh: fresh, Models: b.k.Models.Endpoints(), Name: b.o.Name}
	httpx.Render(w, r, http.StatusOK, Page(p))
}

// page is the assistant page: a conversation (or a new one) and the list.
type page struct {
	View    threadView
	Threads []store.AgentThread
	Cursor  uint64
	Fresh   bool // the index: a new conversation
	Models  []llm.Endpoint
	Name    string
}

// live re-renders a thread for its owner after each of its events. The channel
// is private, so only the owner's tabs receive it.
func (b *battery) live() {
	refresh := func(ctx context.Context, m catalog.Meta, settled bool) templ.Component {
		who, err := b.r.principal(ctx, m.Tenant, m.Actor, b.o.Name)
		if err != nil || who.Role == "" {
			return nil
		}
		who.Agent = ""
		v, err := b.load(ctx, b.q, who, m.Aggregate)
		if err != nil {
			return nil
		}
		threads, err := b.q.ListThreads(ctx, store.ListThreadsParams{Tenant: m.Tenant, Actor: m.Actor})
		if err != nil {
			return nil
		}
		return refreshed(v, threads, settled)
	}
	on := func(settled bool) func(ctx context.Context, m catalog.Meta) templ.Component {
		return func(ctx context.Context, m catalog.Meta) templ.Component { return refresh(ctx, m, settled) }
	}
	draft, keep := on(true), on(false)
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[ThreadStarted]) templ.Component { return keep(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[Asked]) templ.Component { return keep(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[Replied]) templ.Component { return draft(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[ToolRan]) templ.Component { return keep(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[Proposed]) templ.Component { return keep(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[Decided]) templ.Component { return keep(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[RunEnded]) templ.Component { return draft(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[RunRetried]) templ.Component { return keep(ctx, e.Meta) })
	stream.On(b.k.Stream, Channel, func(ctx context.Context, e catalog.Event[ThreadDeleted]) templ.Component { return keep(ctx, e.Meta) })
}
