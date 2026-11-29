package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/action"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
	"github.com/aaronl1011/bootstrap-template/internal/platform/stream"
)

// The runner moves conversations forward, one step per committed event. A step
// reads the thread, does the one thing it needs next (run or propose the tools
// the model asked for, or ask the model again) and records the outcome as
// events, whose commit triggers the next step. So a run is durable: every step
// is in the log, steps are reactors (once per cluster, redelivered if a node
// dies), and a step that lost a race records nothing.
type runner struct {
	q      *store.Queries
	d      *action.Dispatcher
	tb     *toolbox
	models *llm.Router
	hub    *stream.Hub
	roles  func() identity.Roles
	users  func() identity.Directory
	opts   Options
	app    string
	log    *slog.Logger
	proj   *projection.Projector
	head   func(context.Context) (uint64, error) // the event log's last sequence

	mu       sync.Mutex
	inflight map[string]context.CancelFunc
}

// step advances the thread whose event m just committed, if m is still its
// latest: a batch of events triggers one step, from its last.
func (r *runner) step(ctx context.Context, m catalog.Meta) error {
	// Read the thread as of the log's head, not just m: the projector may split
	// an atomic commit across transactions, and a step mustn't see half of one.
	head, err := r.head(ctx)
	if err != nil {
		return err
	}
	if err := r.proj.WaitFor(ctx, max(head, m.Seq)); err != nil {
		return err
	}
	th, err := r.q.GetThread(ctx, store.GetThreadParams{Tenant: m.Tenant, ID: m.Aggregate})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil // deleted
	case err != nil:
		return err
	case uint64(th.Version) != m.Seq || th.Status != StatusRunning:
		return nil
	}
	parent := ctx
	ctx, done := r.track(ctx, th)
	defer done()
	// stopped reports a stop (or delete) cancelling this step: nothing to record.
	// Shutdown is different: the step returns an error, so it's redelivered.
	stopped := func() (bool, error) {
		if parent.Err() != nil {
			return true, parent.Err()
		}
		return ctx.Err() != nil, nil
	}
	rec := Record{ThreadID: th.ID, After: m.Seq}

	who, err := r.principal(ctx, th.Tenant, th.Actor, r.opts.Name)
	if err != nil {
		return err
	}
	if who.Role == "" {
		rec.End = &RunEnded{Status: EndFailed, Error: "You're no longer a member of this workspace."}
		return r.record(ctx, th, rec)
	}

	// First, the calls waiting to run: new ones from the model's last reply, and
	// approved proposals.
	calls, err := r.q.ListCalls(ctx, store.ListCallsParams{Tenant: th.Tenant, ThreadID: th.ID})
	if err != nil {
		return err
	}
	for _, c := range calls {
		if c.State != CallPending && c.State != CallApproved {
			continue
		}
		t := r.tb.Lookup(c.Tool)
		caller := who
		if c.Via != "" {
			caller.Agent = c.Via
		}
		switch {
		case t == nil:
			rec.Results = append(rec.Results, unknownTool(c.ID, c.Tool))
		case c.State == CallPending && (t.Autonomy == catalog.Confirm || proposeOnly(th) && !t.Query):
			rec.Proposals = append(rec.Proposals, Proposed{CallID: c.ID, Tool: t.Name, Args: []byte(c.Args)})
		default:
			res := r.tb.Run(ctx, caller, t, callKey(th.ID, c.ID), []byte(c.Args))
			res.CallID = c.ID
			rec.Results = append(rec.Results, res)
		}
	}
	if len(rec.Results)+len(rec.Proposals) > 0 || th.Kind == KindConnection {
		if s, err := stopped(); s {
			return err
		}
		if th.Kind == KindConnection && len(rec.Results)+len(rec.Proposals) == 0 {
			return nil
		}
		return r.record(ctx, th, rec)
	}

	// Then the model: it hears the results and replies, perhaps with more calls.
	items, err := r.q.ListItems(ctx, store.ListItemsParams{Tenant: th.Tenant, ThreadID: th.ID})
	if err != nil {
		return err
	}
	if n := stepsSinceAsk(items); n >= r.opts.MaxSteps {
		rec.End = &RunEnded{Status: EndLimit, Error: fmt.Sprintf("Stopped after %d steps without finishing. Ask again to continue.", n)}
		return r.record(ctx, th, rec)
	}
	req := r.request(ctx, th, who, items, calls)
	ep, _ := r.models.Lookup(req.Endpoint)
	start := time.Now()
	reply, err := r.generate(ctx, th, req)
	if s, perr := stopped(); s {
		return perr
	}
	if err != nil {
		r.log.WarnContext(ctx, "agent model failed", "thread", th.ID, "endpoint", req.Endpoint, "err", err)
		rec.End = &RunEnded{Status: EndFailed, Error: explain(err)}
		return r.record(ctx, th, rec)
	}
	out := &Replied{
		Text: strings.TrimSpace(reply.Text), Endpoint: ep.Name, Model: ep.Model, Usage: reply.Usage,
		Took: Ms(time.Since(start)), Stop: reply.Stop,
	}
	for i, c := range reply.Calls {
		name := c.Name
		if t := r.tb.Lookup(c.Name); t != nil {
			name = t.Name
		}
		// Our own call IDs: models' are only unique per reply, and some reuse them.
		out.Calls = append(out.Calls, ToolCall{ID: fmt.Sprintf("c%d_%d", m.Seq, i), Tool: name, Args: c.Args})
	}
	rec.Reply = out
	if len(out.Calls) == 0 {
		rec.End = &RunEnded{Status: EndDone}
		if reply.Stop == llm.StopLength {
			rec.End.Error = "The reply hit the length limit."
		}
	}
	return r.record(ctx, th, rec)
}

// record commits a step as the thread's owner (so the events reach their private
// stream), idempotently: a redelivered step records once.
func (r *runner) record(ctx context.Context, th store.AgentThread, rec Record) error {
	who := identity.Principal{Actor: th.Actor, Tenant: th.Tenant, Role: identity.System, Agent: r.opts.Name}
	key := id.Derive("agent.record", fmt.Sprintf("%s/%s/%d", th.Tenant, th.ID, rec.After))
	_, err := r.d.Dispatch(context.WithoutCancel(ctx), action.Request{ID: key, Value: rec, Who: who})
	return err
}

// principal is who the thread's tools act as: its owner with their role today,
// marked as the agent acting for them.
func (r *runner) principal(ctx context.Context, tenant, actor, agent string) (identity.Principal, error) {
	role, err := r.roles()(ctx, actor, tenant)
	if err != nil {
		return identity.Principal{}, err
	}
	return identity.Principal{Actor: actor, Tenant: tenant, Role: role, Agent: agent}, nil
}

// proposeOnly reports a thread whose every change is proposed, Direct tools
// included: a routine's, which runs with nobody watching.
func proposeOnly(th store.AgentThread) bool { return th.Kind == KindRoutine }

func callKey(thread id.ID, call string) id.ID {
	return id.Derive("agent.call", thread.String()+"/"+call)
}

func unknownTool(callID, name string) ToolRan {
	return ToolRan{CallID: callID, OK: false, Result: []byte(fmt.Sprintf(
		`{"ok":false,"error":{"code":"not_found","message":"There's no tool called %q that you may use here."}}`, name))}
}

// generate asks the model, streaming its text to the owner's open tabs as it
// arrives. Rate limits, overloads and network failures are retried a few times.
func (r *runner) generate(ctx context.Context, th store.AgentThread, req llm.Request) (llm.Reply, error) {
	sel := stream.Selector{Tenant: th.Tenant, Actor: th.Actor}
	var reply llm.Reply
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			select {
			case <-time.After(time.Duration(attempt*attempt) * 2 * time.Second):
			case <-ctx.Done():
				return reply, ctx.Err()
			}
		}
		r.push(ctx, sel, draftReset(th.ID.String()))
		reply, err = r.streamOnce(ctx, sel, th, req)
		if err == nil || !llm.Retryable(err) {
			return reply, err
		}
	}
	return reply, err
}

func (r *runner) streamOnce(ctx context.Context, sel stream.Selector, th store.AgentThread, req llm.Request) (llm.Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, r.opts.Timeout)
	defer cancel()
	var pending strings.Builder
	last := time.Now()
	flush := func() {
		if pending.Len() > 0 {
			r.push(ctx, sel, draftText(th.ID.String(), pending.String()))
			pending.Reset()
			last = time.Now()
		}
	}
	reply, err := llm.Collect(func(yield func(llm.Chunk, error) bool) {
		for c, err := range r.models.Stream(ctx, req) {
			if c.Text != "" {
				pending.WriteString(c.Text)
				if time.Since(last) > 50*time.Millisecond {
					flush()
				}
			}
			if !yield(c, err) {
				return
			}
		}
	})
	flush()
	return reply, err
}

func (r *runner) push(ctx context.Context, sel stream.Selector, c templ.Component) {
	if err := r.hub.Push(ctx, sel, Channel, c); err != nil {
		r.log.DebugContext(ctx, "agent push", "err", err)
	}
}

// track lets a stop (or a delete) cancel the thread's step on whichever node
// runs it: RunEnded commits on every node, and the one running it cancels.
func (r *runner) track(ctx context.Context, th store.AgentThread) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	k := th.Tenant + "/" + th.ID.String()
	r.mu.Lock()
	r.inflight[k] = cancel
	r.mu.Unlock()
	return ctx, func() {
		r.mu.Lock()
		delete(r.inflight, k)
		r.mu.Unlock()
		cancel()
	}
}

func (r *runner) cancel(tenant string, thread id.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.inflight[tenant+"/"+thread.String()]; ok {
		c()
	}
}

func stepsSinceAsk(items []store.AgentItem) int {
	n := 0
	for i := len(items) - 1; i >= 0 && items[i].Kind != "ask"; i-- {
		if items[i].Kind == "reply" {
			n++
		}
	}
	return n
}

// explain turns a model failure into a sentence for the person.
func explain(err error) string {
	var e *llm.Error
	switch {
	case errors.Is(err, llm.ErrNoModel):
		return "No model is connected. See Assistant → Connections."
	case errors.As(err, &e) && (e.Status == 401 || e.Status == 403):
		return fmt.Sprintf("The %s model endpoint refused the API key (%d): %s", e.Endpoint, e.Status, e.Message)
	case errors.As(err, &e) && e.Status == 404:
		return fmt.Sprintf("The %s model endpoint doesn't know that model, or the URL is wrong (404): %s", e.Endpoint, e.Message)
	case errors.As(err, &e) && e.Status == 0:
		return fmt.Sprintf("Couldn't reach the %s model endpoint: %s", e.Endpoint, e.Message)
	case errors.As(err, &e):
		return fmt.Sprintf("The %s model endpoint failed (%d): %s", e.Endpoint, e.Status, e.Message)
	case errors.Is(err, context.DeadlineExceeded):
		return "The model took too long to answer."
	}
	return "The model failed: " + err.Error()
}
