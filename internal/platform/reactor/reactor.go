// Package reactor runs side effects in response to events: sending an email when
// someone is invited, calling a webhook, starting a job. Projections run on every
// node; a reactor runs once per event across the whole cluster.
//
// Each reactor is a durable JetStream consumer, shared by all nodes, so an event is
// handled by one of them. Delivery is at least once: a failing handler is retried
// with backoff, so handlers must be idempotent (key external calls by the event ID).
// A reactor only sees events committed after it was first deployed. Before it runs,
// the node's projections are caught up to the event, so it reads current state.
//
//	reactor.On(k.Reactors, "invite-mailer", func(ctx context.Context, e catalog.Event[Invited]) error {
//	    return k.Mailer.Send(ctx, …)
//	})
package reactor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"regexp"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/eventlog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
)

// MaxDeliver bounds attempts. After the last one the event is logged and dropped.
const MaxDeliver = 8

// backoff is the wait before each redelivery.
var backoff = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour}

type reg struct {
	name    string
	typ     reflect.Type
	fn      func(context.Context, catalog.Envelope) error
	timeout time.Duration
	workers int
}

// Option tunes a reactor.
type Option func(*reg)

// Timeout bounds one handler run (default 50 s). Longer runs are fine: while a
// handler works, its event is kept from redelivery, until the node running it
// stops (then another node takes it).
func Timeout(d time.Duration) Option { return func(r *reg) { r.timeout = d } }

// Concurrency lets a node run up to n of the reactor's events at once (default 1:
// one at a time, in order). Use it for slow, independent work such as calling a
// model; ordering between events is then up to the handler.
func Concurrency(n int) Option { return func(r *reg) { r.workers = max(n, 1) } }

// heartbeat is how often a running handler tells JetStream it's still working.
const heartbeat = 20 * time.Second

// Set holds every reactor.
type Set struct {
	cat  *catalog.Catalog
	proj *projection.Projector
	log  *slog.Logger
	regs []reg
	seen map[string]bool
}

// New creates an empty set.
func New(c *catalog.Catalog, p *projection.Projector, log *slog.Logger) *Set {
	return &Set{cat: c, proj: p, log: log.With("component", "reactor"), seen: map[string]bool{}}
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// On registers a reactor for events of type E. name identifies its durable consumer:
// keep it stable, because renaming it starts a fresh reactor that sees only new events.
func On[E any](s *Set, name string, fn func(ctx context.Context, e catalog.Event[E]) error, opts ...Option) {
	if !nameRe.MatchString(name) {
		panic(fmt.Sprintf("reactor: invalid name %q (lower-case letters, digits, - and _)", name))
	}
	if s.seen[name] {
		panic(fmt.Sprintf("reactor: %q registered twice", name))
	}
	s.seen[name] = true
	r := reg{
		name: name,
		typ:  reflect.TypeFor[E](),
		fn: func(ctx context.Context, env catalog.Envelope) error {
			e, err := catalog.Decode[E](env)
			if err != nil {
				return err
			}
			return fn(ctx, e)
		},
		timeout: 50 * time.Second,
		workers: 1,
	}
	for _, o := range opts {
		o(&r)
	}
	s.regs = append(s.regs, r)
}

// Start creates (or resumes) each reactor's consumer and begins handling.
func (s *Set) Start(ctx context.Context, el *eventlog.Log) error {
	js := el.JetStream()
	for _, r := range s.regs {
		def, ok := s.cat.EventFor(r.typ)
		if !ok {
			return fmt.Errorf("reactor %s: unregistered event type %s", r.name, r.typ)
		}
		cons, err := js.CreateOrUpdateConsumer(ctx, eventlog.StreamName, jetstream.ConsumerConfig{
			Durable:       "react_" + r.name,
			Description:   "reactor " + r.name + " on " + def.Name,
			FilterSubject: eventlog.EventFilter(def.Name),
			DeliverPolicy: jetstream.DeliverNewPolicy,
			AckPolicy:     jetstream.AckExplicitPolicy,
			AckWait:       time.Minute,
			MaxDeliver:    MaxDeliver,
			MaxAckPending: max(64, 2*r.workers),
		})
		if err != nil {
			return fmt.Errorf("reactor %s: consumer: %w", r.name, err)
		}
		slots := make(chan struct{}, r.workers)
		cc, err := cons.Consume(func(m jetstream.Msg) {
			if r.workers == 1 {
				s.handle(ctx, r, m)
				return
			}
			slots <- struct{}{} // backpressure: the next message waits for a free slot
			go func() {
				defer func() { <-slots }()
				s.handle(ctx, r, m)
			}()
		})
		if err != nil {
			return fmt.Errorf("reactor %s: consume: %w", r.name, err)
		}
		go func() { <-ctx.Done(); cc.Stop() }()
	}
	return nil
}

func (s *Set) handle(ctx context.Context, r reg, m jetstream.Msg) {
	env, err := eventlog.FromMsg(m)
	if err != nil {
		s.log.Error("malformed event", "reactor", r.name, "subject", m.Subject(), "err", err)
		_ = m.Term()
		return
	}
	attempt := 1
	if md, err := m.Metadata(); err == nil {
		attempt = int(md.NumDelivered)
	}
	// Read-your-writes for reactors: local projections include the event first.
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = s.proj.WaitFor(wctx, env.Seq)
	cancel()
	if err == nil {
		hctx, cancel := context.WithTimeout(ctx, r.timeout)
		stop := keepAlive(m)
		err = safely(func() error { return r.fn(hctx, env) })
		stop()
		cancel()
	}
	if err == nil {
		_ = m.Ack()
		return
	}
	if ctx.Err() != nil {
		_ = m.Nak() // shutting down: another node (or our restart) takes it
		return
	}
	if attempt >= MaxDeliver {
		s.log.Error("reactor gave up", "reactor", r.name, "event", env.Name, "seq", env.Seq, "attempts", attempt, "err", err)
		_ = m.Term()
		return
	}
	delay := backoff[min(attempt-1, len(backoff)-1)]
	s.log.Warn("reactor failed, retrying", "reactor", r.name, "event", env.Name, "seq", env.Seq, "attempt", attempt, "in", delay, "err", err)
	_ = m.NakWithDelay(delay)
}

// keepAlive holds off redelivery while a handler runs past part of AckWait.
func keepAlive(m jetstream.Msg) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(heartbeat)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				_ = m.InProgress()
			case <-done:
				return
			}
		}
	}()
	return func() { close(done) }
}

func safely(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = errors.New(fmt.Sprint("panic: ", p))
		}
	}()
	return fn()
}
