package agent

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
)

func project(p *projection.Projector) {
	// on wraps a thread event: it runs fn, then moves the thread's version on.
	on := func(ctx context.Context, tx *sql.Tx, m catalog.Meta, fn func(*store.Queries) error) error {
		q := store.New(tx)
		if err := fn(q); err != nil {
			return err
		}
		return q.TouchThread(ctx, store.TouchThreadParams{Version: int64(m.Seq), UpdatedAt: ts(m.Time), Tenant: m.Tenant, ID: m.Aggregate})
	}
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[ThreadStarted]) error {
		q := store.New(tx)
		if !e.Data.Routine.IsZero() {
			if err := q.RoutineRan(ctx, store.RoutineRanParams{
				LastThread: e.Aggregate, LastRun: ts(e.Time), Tenant: e.Tenant, ID: e.Data.Routine,
			}); err != nil {
				return err
			}
		}
		return q.InsertThread(ctx, store.InsertThreadParams{
			Tenant: e.Tenant, ID: e.Aggregate, Actor: e.Actor, Kind: e.Data.Kind, Title: e.Data.Title,
			Endpoint: e.Data.Endpoint, Routine: e.Data.Routine, Version: int64(e.Seq), CreatedAt: ts(e.Time), UpdatedAt: ts(e.Time),
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[RoutineSet]) error {
		return store.New(tx).UpsertRoutine(ctx, store.UpsertRoutineParams{
			Tenant: e.Tenant, ID: e.Aggregate, Actor: e.Actor, Name: e.Data.Name, Instructions: e.Data.Instructions,
			Schedule: e.Data.Schedule, Zone: e.Data.Zone, Version: int64(e.Seq), CreatedAt: ts(e.Time),
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[RoutineRemoved]) error {
		return store.New(tx).DeleteRoutine(ctx, store.DeleteRoutineParams{Tenant: e.Tenant, ID: e.Aggregate})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[Asked]) error {
		return on(ctx, tx, e.Meta, func(q *store.Queries) error {
			if e.Data.Endpoint != "" {
				if err := q.SetThreadEndpoint(ctx, store.SetThreadEndpointParams{Endpoint: e.Data.Endpoint, Tenant: e.Tenant, ID: e.Aggregate}); err != nil {
					return err
				}
			}
			if err := q.InsertItem(ctx, store.InsertItemParams{
				Tenant: e.Tenant, ThreadID: e.Aggregate, Seq: int64(e.Seq), Kind: "ask", Text: e.Data.Text, CreatedAt: ts(e.Time),
			}); err != nil {
				return err
			}
			return status(ctx, q, e.Meta, StatusRunning)
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[Replied]) error {
		return on(ctx, tx, e.Meta, func(q *store.Queries) error {
			if err := q.InsertItem(ctx, store.InsertItemParams{
				Tenant: e.Tenant, ThreadID: e.Aggregate, Seq: int64(e.Seq), Kind: "reply", Text: e.Data.Text,
				Detail: e.Data.Model, CreatedAt: ts(e.Time),
			}); err != nil {
				return err
			}
			for i, c := range e.Data.Calls {
				if err := q.InsertCall(ctx, store.InsertCallParams{
					Tenant: e.Tenant, ThreadID: e.Aggregate, ID: c.ID, ItemSeq: int64(e.Seq), Position: int64(i),
					Tool: c.Tool, Args: string(c.Args), State: CallPending,
				}); err != nil {
					return err
				}
			}
			return q.AddUsage(ctx, store.AddUsageParams{
				TokensIn: int64(e.Data.Usage.In), TokensOut: int64(e.Data.Usage.Out), Tenant: e.Tenant, ID: e.Aggregate,
			})
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[ToolRan]) error {
		return on(ctx, tx, e.Meta, func(q *store.Queries) error {
			state := CallDone
			if !e.Data.OK {
				state = CallFailed
			}
			if err := q.SetCallResult(ctx, store.SetCallResultParams{
				State: state, Result: string(e.Data.Result), Tenant: e.Tenant, ThreadID: e.Aggregate, ID: e.Data.CallID,
			}); err != nil {
				return err
			}
			return settle(ctx, q, e.Meta)
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[Proposed]) error {
		return on(ctx, tx, e.Meta, func(q *store.Queries) error {
			_, err := q.GetCall(ctx, store.GetCallParams{Tenant: e.Tenant, ThreadID: e.Aggregate, ID: e.Data.CallID})
			switch {
			case err == nil: // a call from a reply
				err = q.SetCallState(ctx, store.SetCallStateParams{State: CallProposed, Tenant: e.Tenant, ThreadID: e.Aggregate, ID: e.Data.CallID})
			case errors.Is(err, sql.ErrNoRows): // a connected agent's
				err = q.InsertCall(ctx, store.InsertCallParams{
					Tenant: e.Tenant, ThreadID: e.Aggregate, ID: e.Data.CallID, ItemSeq: int64(e.Seq),
					Tool: e.Data.Tool, Args: string(e.Data.Args), State: CallProposed, Via: e.Data.Via,
				})
			}
			if err != nil {
				return err
			}
			return status(ctx, q, e.Meta, StatusWaiting)
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[Decided]) error {
		return on(ctx, tx, e.Meta, func(q *store.Queries) error {
			state := CallDeclined
			if e.Data.Approve {
				state = CallApproved
			}
			if err := q.SetCallState(ctx, store.SetCallStateParams{State: state, Tenant: e.Tenant, ThreadID: e.Aggregate, ID: e.Data.CallID}); err != nil {
				return err
			}
			if e.Data.Approve {
				return status(ctx, q, e.Meta, StatusRunning) // it runs now
			}
			return settle(ctx, q, e.Meta)
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[RunEnded]) error {
		return on(ctx, tx, e.Meta, func(q *store.Queries) error {
			if e.Data.Status != EndDone {
				if err := q.InsertItem(ctx, store.InsertItemParams{
					Tenant: e.Tenant, ThreadID: e.Aggregate, Seq: int64(e.Seq), Kind: "note", Text: e.Data.Error,
					Detail: e.Data.Status, CreatedAt: ts(e.Time),
				}); err != nil {
					return err
				}
			}
			s := StatusIdle
			if e.Data.Status == EndFailed {
				s = StatusFailed
			}
			return status(ctx, q, e.Meta, s)
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[RunRetried]) error {
		return on(ctx, tx, e.Meta, func(q *store.Queries) error { return status(ctx, q, e.Meta, StatusRunning) })
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[ThreadDeleted]) error {
		q := store.New(tx)
		if err := q.DeleteCalls(ctx, store.DeleteCallsParams{Tenant: e.Tenant, ThreadID: e.Aggregate}); err != nil {
			return err
		}
		if err := q.DeleteItems(ctx, store.DeleteItemsParams{Tenant: e.Tenant, ThreadID: e.Aggregate}); err != nil {
			return err
		}
		return q.DeleteThread(ctx, store.DeleteThreadParams{Tenant: e.Tenant, ID: e.Aggregate})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[KeyAdded]) error {
		return store.New(tx).InsertKey(ctx, store.InsertKeyParams{
			Tenant: e.Tenant, ID: e.Aggregate, Actor: e.Actor, Name: e.Data.Name, Hash: e.Data.Hash,
			Prefix: e.Data.Prefix, Access: e.Data.Access, CreatedAt: ts(e.Time),
		})
	})
	projection.On(p, func(ctx context.Context, tx *sql.Tx, e catalog.Event[KeyRevoked]) error {
		return store.New(tx).DeleteKey(ctx, store.DeleteKeyParams{Tenant: e.Tenant, ID: e.Aggregate})
	})
}

func status(ctx context.Context, q *store.Queries, m catalog.Meta, s string) error {
	return q.SetThreadStatus(ctx, store.SetThreadStatusParams{Status: s, Tenant: m.Tenant, ID: m.Aggregate})
}

// settle sets the status after a call resolves: waiting while anything is still
// proposed, else running for a chat (the model hears the results next) and idle
// for a connection (it has no model to tell). A run that was stopped stays so.
func settle(ctx context.Context, q *store.Queries, m catalog.Meta) error {
	n, err := q.CountProposed(ctx, store.CountProposedParams{Tenant: m.Tenant, ThreadID: m.Aggregate})
	if err != nil {
		return err
	}
	th, err := q.GetThread(ctx, store.GetThreadParams{Tenant: m.Tenant, ID: m.Aggregate})
	if err != nil {
		return err
	}
	switch {
	case th.Status == StatusIdle || th.Status == StatusFailed:
		return nil
	case n > 0:
		return status(ctx, q, m, StatusWaiting)
	case th.Kind == KindConnection:
		return status(ctx, q, m, StatusIdle)
	}
	return status(ctx, q, m, StatusRunning)
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
