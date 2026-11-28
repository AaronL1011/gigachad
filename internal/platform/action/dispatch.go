// Package action executes actions. It's the one way state changes, whoever calls:
// a browser form, htmx, a web component, the offline outbox, an agent or a job.
//
// Each dispatch runs: decode → validate → idempotency check → handler → atomic append
// with optimistic concurrency. On conflict it waits for local projections to catch up
// and re-runs the handler against fresh state.
package action

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/db"
	"github.com/aaronl1011/bootstrap-template/internal/platform/eventlog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
)

// Request is one action invocation.
type Request struct {
	Name    string
	ID      id.ID  // idempotency key; zero = generate
	Payload []byte // JSON
	Who     identity.Principal
}

// Result describes what an action committed.
type Result struct {
	ActionID  id.ID
	Seq       uint64 // last committed sequence (0 if the action emitted nothing)
	Events    []catalog.Envelope
	Duplicate bool // the action had already been committed; nothing new happened
}

// Dispatcher runs actions.
type Dispatcher struct {
	cat  *catalog.Catalog
	db   *db.DB
	proj *projection.Projector
	log  *slog.Logger
	el   *eventlog.Log

	// MaxAttempts bounds conflict retries.
	MaxAttempts int
}

// New creates a dispatcher. It can't dispatch until Attach provides the event log.
func New(c *catalog.Catalog, d *db.DB, p *projection.Projector, log *slog.Logger) *Dispatcher {
	return &Dispatcher{cat: c, db: d, proj: p, log: log, MaxAttempts: 10}
}

// Attach wires the event log once the bus is up.
func (d *Dispatcher) Attach(l *eventlog.Log) { d.el = l }

// Projector exposes the projector (for WaitFor in transports).
func (d *Dispatcher) Projector() *projection.Projector { return d.proj }

// Dispatch runs one action to completion.
func (d *Dispatcher) Dispatch(ctx context.Context, req Request) (Result, error) {
	def, ok := d.cat.LookupAction(req.Name)
	if !ok {
		return Result{}, catalog.NotFound("unknown action " + req.Name)
	}
	if err := identity.ValidTenant(req.Who.Tenant); err != nil {
		return Result{}, catalog.Forbidden("no tenant")
	}
	v, err := def.Decode(req.Payload)
	if err != nil {
		return Result{}, err
	}
	if req.ID.IsZero() {
		req.ID = id.New()
	}
	res := Result{ActionID: req.ID}

	if seq, err := projection.ActionSeq(ctx, d.db.R, req.Who.Tenant, req.ID.String()); err != nil {
		return res, err
	} else if seq > 0 {
		res.Seq, res.Duplicate = seq, true
		return res, nil
	}

	for attempt := 1; ; attempt++ {
		cmd := catalog.NewCmd(d.cat, req.ID, def.Name, req.Who.Actor, req.Who.Tenant, time.Now().UTC())
		if err := def.Handle(ctx, cmd, v); err != nil {
			return res, err
		}
		if err := cmd.Err(); err != nil {
			return res, err
		}
		envs, err := d.el.Append(ctx, cmd)
		switch {
		case err == nil:
			res.Events = envs
			if len(envs) > 0 {
				res.Seq = envs[len(envs)-1].Seq
			}
			return res, nil
		case errors.Is(err, eventlog.ErrDuplicate):
			return d.duplicate(ctx, res, req)
		case errors.Is(err, eventlog.ErrConflict) && attempt < d.MaxAttempts:
			d.log.DebugContext(ctx, "action conflict, retrying", "action", def.Name, "attempt", attempt)
			if err := d.catchUp(ctx); err != nil {
				return res, err
			}
			// Jittered backoff breaks lockstep between writers racing on one aggregate.
			if err := sleep(ctx, time.Duration(rand.Int64N(int64(attempt)*int64(2*time.Millisecond)))); err != nil {
				return res, err
			}
		case errors.Is(err, eventlog.ErrConflict):
			return res, catalog.Conflict("too much contention, try again")
		default:
			return res, fmt.Errorf("action %s: %w", def.Name, err)
		}
	}
}

// catchUp waits for local projections to reach the current log head, so a re-run
// handler reads the state that caused the conflict.
func (d *Dispatcher) catchUp(ctx context.Context) error {
	head, err := d.el.LastSeq(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return d.proj.WaitFor(ctx, head)
}

// duplicate resolves a concurrent retry of an already-committed action into its result.
func (d *Dispatcher) duplicate(ctx context.Context, res Result, req Request) (Result, error) {
	for range 50 {
		if err := d.catchUp(ctx); err != nil {
			return res, err
		}
		seq, err := projection.ActionSeq(ctx, d.db.R, req.Who.Tenant, req.ID.String())
		if err != nil {
			return res, err
		}
		if seq > 0 {
			res.Seq, res.Duplicate = seq, true
			return res, nil
		}
		if err := sleep(ctx, 20*time.Millisecond); err != nil { // the original is still in flight
			return res, err
		}
	}
	return res, catalog.Conflict("action is already in progress")
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
