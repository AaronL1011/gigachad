package agent

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
)

// Thread statuses (the read model's; derived from the events).
const (
	StatusIdle    = "idle"
	StatusRunning = "running" // the assistant is working
	StatusWaiting = "waiting" // something awaits the person's approval
	StatusFailed  = "failed"
)

// Call states.
const (
	CallPending  = "pending"
	CallProposed = "proposed"
	CallApproved = "approved"
	CallDeclined = "declined"
	CallDone     = "done"
	CallFailed   = "failed"
)

type reader interface {
	GetThread(ctx context.Context, arg store.GetThreadParams) (store.AgentThread, error)
	ListCalls(ctx context.Context, arg store.ListCallsParams) ([]store.AgentCall, error)
	GetKey(ctx context.Context, arg store.GetKeyParams) (store.AgentKey, error)
	GetRoutine(ctx context.Context, arg store.GetRoutineParams) (store.AgentRoutine, error)
}

type handlers struct {
	q      reader
	models *llm.Router
}

// own returns the caller's thread, or nil if it doesn't exist. Someone else's
// thread doesn't exist either, as far as the caller can tell.
func (h *handlers) own(ctx context.Context, c *catalog.Cmd, thread id.ID) (*store.AgentThread, error) {
	th, err := h.q.GetThread(ctx, store.GetThreadParams{Tenant: c.Tenant, ID: thread})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	case th.Actor != c.Actor:
		return nil, nil
	}
	return &th, nil
}

func (h *handlers) mustOwn(ctx context.Context, c *catalog.Cmd, thread id.ID) (*store.AgentThread, error) {
	th, err := h.own(ctx, c, thread)
	if err == nil && th == nil {
		err = catalog.NotFound("no such conversation")
	}
	return th, err
}

func (h *handlers) ask(ctx context.Context, c *catalog.Cmd, a Ask) error {
	if a.Endpoint != "" {
		if _, ok := h.models.Lookup(a.Endpoint); !ok {
			return catalog.Invalid("endpoint", "no model is connected by that name")
		}
	}
	if _, ok := h.models.Lookup(""); !ok {
		return catalog.Conflict("No model is connected yet. See Assistant → Connections.")
	}
	th, err := h.own(ctx, c, a.ThreadID)
	if err != nil {
		return err
	}
	if th == nil {
		if _, err := h.q.GetThread(ctx, store.GetThreadParams{Tenant: c.Tenant, ID: a.ThreadID}); err == nil {
			return catalog.Conflict("that conversation ID is taken") // someone else's: start another
		}
		c.ExpectNew(a.ThreadID)
		c.Emit(a.ThreadID, ThreadStarted{Title: title(a.Text), Kind: KindChat, Endpoint: a.Endpoint})
		c.Emit(a.ThreadID, Asked{Text: a.Text, Endpoint: a.Endpoint})
		return nil
	}
	c.Expect(a.ThreadID, uint64(th.Version))
	switch {
	case th.Kind == KindConnection:
		return catalog.Invalid("thread_id", "agents connected with a key can't be asked from here")
	case th.Status == StatusRunning:
		return catalog.Conflict("The assistant is still working. Wait for it, or stop it.")
	case th.Status == StatusWaiting:
		// Moving on declines what's waiting: the model hears so, and can propose again.
		if err := h.declinePending(ctx, c, th); err != nil {
			return err
		}
	}
	c.Emit(a.ThreadID, Asked{Text: a.Text, Endpoint: a.Endpoint})
	return nil
}

func (h *handlers) declinePending(ctx context.Context, c *catalog.Cmd, th *store.AgentThread) error {
	calls, err := h.q.ListCalls(ctx, store.ListCallsParams{Tenant: c.Tenant, ThreadID: th.ID})
	if err != nil {
		return err
	}
	for _, call := range calls {
		if call.State == CallProposed {
			c.Emit(th.ID, Decided{CallID: call.ID, Approve: false, Auto: true})
		}
	}
	return nil
}

func (h *handlers) decide(ctx context.Context, c *catalog.Cmd, a Decide) error {
	th, err := h.mustOwn(ctx, c, a.ThreadID)
	if err != nil {
		return err
	}
	calls, err := h.q.ListCalls(ctx, store.ListCallsParams{Tenant: c.Tenant, ThreadID: th.ID})
	if err != nil {
		return err
	}
	for _, call := range calls {
		if call.ID != a.CallID {
			continue
		}
		if call.State != CallProposed {
			return catalog.Conflict("That's already been decided.")
		}
		c.Expect(th.ID, uint64(th.Version))
		c.Emit(th.ID, Decided{CallID: a.CallID, Approve: a.Approve})
		return nil
	}
	return catalog.NotFound("no such proposal")
}

func (h *handlers) stop(ctx context.Context, c *catalog.Cmd, a Stop) error {
	th, err := h.mustOwn(ctx, c, a.ThreadID)
	if err != nil || (th.Status != StatusRunning && th.Status != StatusWaiting) {
		return err // nothing to stop
	}
	c.Expect(th.ID, uint64(th.Version))
	if err := h.declinePending(ctx, c, th); err != nil {
		return err
	}
	c.Emit(th.ID, RunEnded{Status: EndStopped})
	return nil
}

func (h *handlers) retry(ctx context.Context, c *catalog.Cmd, a Retry) error {
	th, err := h.mustOwn(ctx, c, a.ThreadID)
	if err != nil || th.Status != StatusFailed {
		return err
	}
	c.Expect(th.ID, uint64(th.Version))
	c.Emit(th.ID, RunRetried{})
	return nil
}

func (h *handlers) deleteThread(ctx context.Context, c *catalog.Cmd, a DeleteThread) error {
	th, err := h.own(ctx, c, a.ThreadID)
	if err != nil || th == nil {
		return err // already gone
	}
	c.Expect(th.ID, uint64(th.Version))
	c.Emit(th.ID, ThreadDeleted{})
	return nil
}

func (h *handlers) revokeKey(ctx context.Context, c *catalog.Cmd, a RevokeKey) error {
	k, err := h.q.GetKey(ctx, store.GetKeyParams{Tenant: c.Tenant, ID: a.KeyID})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && k.Actor != c.Actor) {
		return nil // already gone (or never theirs)
	}
	if err != nil {
		return err
	}
	c.Emit(a.KeyID, KeyRevoked{})
	return nil
}

func (h *handlers) addKey(_ context.Context, c *catalog.Cmd, a AddKey) error {
	c.ExpectNew(a.KeyID)
	c.Emit(a.KeyID, KeyAdded{Name: a.Name, Hash: a.Hash, Prefix: a.Prefix, Access: a.Access})
	return nil
}

// record writes one runner step. A step computed from an older version of the
// thread than the current one lost a race (a stop, a duplicate delivery), so it
// records only the results of tools that did run and aren't recorded yet;
// whatever moved the thread on has started its own step.
func (h *handlers) record(ctx context.Context, c *catalog.Cmd, a Record) error {
	th, err := h.q.GetThread(ctx, store.GetThreadParams{Tenant: c.Tenant, ID: a.ThreadID})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil // deleted
	case err != nil:
		return err
	}
	c.Expect(a.ThreadID, uint64(th.Version))
	if uint64(th.Version) != a.After {
		calls, err := h.q.ListCalls(ctx, store.ListCallsParams{Tenant: c.Tenant, ThreadID: th.ID})
		if err != nil {
			return err
		}
		open := map[string]bool{}
		for _, call := range calls {
			open[call.ID] = call.State == CallPending || call.State == CallApproved
		}
		for _, r := range a.Results {
			if open[r.CallID] {
				c.Emit(a.ThreadID, r)
			}
		}
		return nil
	}
	if a.Reply != nil {
		c.Emit(a.ThreadID, *a.Reply)
	}
	for _, r := range a.Results {
		c.Emit(a.ThreadID, r)
	}
	for _, p := range a.Proposals {
		c.Emit(a.ThreadID, p)
	}
	if a.End != nil {
		c.Emit(a.ThreadID, *a.End)
	}
	return nil
}

func (h *handlers) propose(ctx context.Context, c *catalog.Cmd, a Propose) error {
	th, err := h.q.GetThread(ctx, store.GetThreadParams{Tenant: c.Tenant, ID: a.ThreadID})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		c.ExpectNew(a.ThreadID)
		c.Emit(a.ThreadID, ThreadStarted{Title: a.Title, Kind: KindConnection})
	case err != nil:
		return err
	default:
		c.Expect(a.ThreadID, uint64(th.Version))
	}
	c.Emit(a.ThreadID, a.Proposal)
	return nil
}

// routine returns the caller's routine, or nil (someone else's doesn't exist either).
func (h *handlers) routine(ctx context.Context, c *catalog.Cmd, routine id.ID) (*store.AgentRoutine, error) {
	rt, err := h.q.GetRoutine(ctx, store.GetRoutineParams{Tenant: c.Tenant, ID: routine})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	case rt.Actor != c.Actor:
		return nil, nil // and a new one can't take its ID: ExpectNew refuses
	}
	return &rt, nil
}

func (h *handlers) setRoutine(ctx context.Context, c *catalog.Cmd, a SetRoutine) error {
	rt, err := h.routine(ctx, c, a.RoutineID)
	if err != nil {
		return err
	}
	if rt == nil {
		c.ExpectNew(a.RoutineID)
	} else {
		c.Expect(a.RoutineID, uint64(rt.Version))
	}
	zone := a.Zone
	if zone == "UTC" {
		zone = ""
	}
	c.Emit(a.RoutineID, RoutineSet{
		Name: strings.TrimSpace(a.Name), Instructions: strings.TrimSpace(a.Instructions),
		Schedule: strings.Join(strings.Fields(a.Schedule), " "), Zone: zone,
	})
	return nil
}

func (h *handlers) removeRoutine(ctx context.Context, c *catalog.Cmd, a RemoveRoutine) error {
	rt, err := h.routine(ctx, c, a.RoutineID)
	if err != nil || rt == nil {
		return err // nil: already gone (or never theirs)
	}
	c.Expect(a.RoutineID, uint64(rt.Version))
	c.Emit(a.RoutineID, RoutineRemoved{})
	return nil
}

// runRoutine starts a run: a conversation that begins with the routine's
// instructions, and proposes whatever it would change.
func (h *handlers) runRoutine(ctx context.Context, c *catalog.Cmd, a RunRoutine) error {
	rt, err := h.routine(ctx, c, a.RoutineID)
	if err == nil && rt == nil {
		err = catalog.NotFound("no such routine")
	}
	if err != nil {
		return err
	}
	if _, ok := h.models.Lookup(""); !ok {
		return catalog.Conflict("No model is connected yet. See Assistant → Connections.")
	}
	c.ExpectNew(a.ThreadID)
	c.Emit(a.ThreadID, ThreadStarted{Title: rt.Name, Kind: KindRoutine, Routine: rt.ID})
	c.Emit(a.ThreadID, Asked{Text: rt.Instructions})
	return nil
}

// title is a thread's name: the start of its first message.
func title(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	if r := []rune(t); len(r) > 60 {
		t = strings.TrimSpace(string(r[:60])) + "…"
	}
	return t
}
