// Package catalog is the registry of every message in the system: actions (commands
// that ask for change) and events (facts that record it). Both are plain Go structs
// with versioned names. Everything else, from wire decoding and validation to the event
// log, projections, streams, generated TypeScript and agent tool schemas, is derived
// from what is registered here.
//
//	catalog.DefineAction(c, "notes.create.v1", createNote, catalog.Doc("Create a note"))
//	catalog.DefineEvent[NoteCreated](c, "notes.created.v1")
package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sync"
)

// Handler decides what an action means. It reads whatever state it needs, declares
// concurrency expectations, and emits events on the Cmd. It must not write state
// directly: events are the only way data changes.
type Handler[A any] func(ctx context.Context, c *Cmd, a A) error

// Validator is implemented by actions (and events) that check their own invariants.
type Validator interface{ Validate() error }

// ActionDef describes a registered action.
type ActionDef struct {
	Name string
	Doc  string
	Type reflect.Type

	decode func([]byte) (any, error)
	handle func(context.Context, *Cmd, any) error
}

// Decode parses and validates a JSON payload into the action's struct. Unknown fields
// are rejected, because the wire contract is strict.
func (d *ActionDef) Decode(payload []byte) (any, error) { return d.decode(payload) }

// Handle runs the handler with a value from Decode.
func (d *ActionDef) Handle(ctx context.Context, c *Cmd, v any) error { return d.handle(ctx, c, v) }

// EventDef describes a registered event.
type EventDef struct {
	Name string
	Doc  string
	Type reflect.Type
}

// Option configures a registration.
type Option func(*options)

type options struct{ doc string }

// Doc attaches a human (and agent) readable description.
func Doc(s string) Option { return func(o *options) { o.doc = s } }

// Catalog holds every registered action and event.
type Catalog struct {
	mu      sync.RWMutex
	actions map[string]*ActionDef
	events  map[string]*EventDef
	byType  map[reflect.Type]*EventDef
}

// New returns an empty catalog.
func New() *Catalog {
	return &Catalog{actions: map[string]*ActionDef{}, events: map[string]*EventDef{}, byType: map[reflect.Type]*EventDef{}}
}

// nameRe enforces versioned, dotted, lower-case names: domain.verb.vN.
var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+\.v[1-9][0-9]*$`)

// DefineAction registers an action type with its handler. Registration errors are
// programming errors and panic at startup (the kernel reports which module).
func DefineAction[A any](c *Catalog, name string, h Handler[A], opts ...Option) {
	t := reflect.TypeFor[A]()
	mustStruct(t, name)
	o := apply(opts)
	def := &ActionDef{
		Name: name, Doc: o.doc, Type: t,
		decode: func(b []byte) (any, error) {
			var a A
			if err := decodeStrict(b, &a); err != nil {
				return nil, Invalid("", "malformed payload: "+err.Error())
			}
			if err := validate(&a); err != nil {
				return nil, err
			}
			return a, nil
		},
		handle: func(ctx context.Context, cmd *Cmd, v any) error { return h(ctx, cmd, v.(A)) },
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, dup := c.actions[name]; dup {
		panic(fmt.Sprintf("catalog: action %q registered twice", name))
	}
	c.actions[name] = def
}

// DefineEvent registers an event type.
func DefineEvent[E any](c *Catalog, name string, opts ...Option) {
	t := reflect.TypeFor[E]()
	mustStruct(t, name)
	o := apply(opts)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, dup := c.events[name]; dup {
		panic(fmt.Sprintf("catalog: event %q registered twice", name))
	}
	if prev, dup := c.byType[t]; dup {
		panic(fmt.Sprintf("catalog: type %s already registered as %q", t, prev.Name))
	}
	def := &EventDef{Name: name, Doc: o.doc, Type: t}
	c.events[name] = def
	c.byType[t] = def
}

// LookupAction returns a registered action by name.
func (c *Catalog) LookupAction(name string) (*ActionDef, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	d, ok := c.actions[name]
	return d, ok
}

// LookupEvent returns a registered event by name.
func (c *Catalog) LookupEvent(name string) (*EventDef, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	d, ok := c.events[name]
	return d, ok
}

// EventFor returns the event registered for a Go type.
func (c *Catalog) EventFor(t reflect.Type) (*EventDef, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	d, ok := c.byType[t]
	return d, ok
}

// EventName returns the registered name of E, or an error naming the missing type.
func EventName[E any](c *Catalog) (string, error) {
	t := reflect.TypeFor[E]()
	if d, ok := c.EventFor(t); ok {
		return d.Name, nil
	}
	return "", fmt.Errorf("catalog: event type %s is not registered", t)
}

// Actions returns all actions sorted by name.
func (c *Catalog) Actions() []*ActionDef { return sorted(c, c.actions) }

// Events returns all events sorted by name.
func (c *Catalog) Events() []*EventDef { return sorted(c, c.events) }

func sorted[T any](c *Catalog, m map[string]*T) []*T {
	c.mu.RLock()
	defer c.mu.RUnlock()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]*T, len(keys))
	for i, k := range keys {
		out[i] = m[k]
	}
	return out
}

func mustStruct(t reflect.Type, name string) {
	if !nameRe.MatchString(name) {
		panic(fmt.Sprintf("catalog: %q is not a valid name (want domain.verb.vN, lower-case)", name))
	}
	if t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("catalog: %q must be a struct type, got %s", name, t))
	}
}

func apply(opts []Option) options {
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	return o
}

func validate(v any) error {
	if val, ok := v.(Validator); ok {
		return val.Validate()
	}
	if val, ok := reflect.ValueOf(v).Elem().Interface().(Validator); ok {
		return val.Validate()
	}
	return nil
}

func decodeStrict(b []byte, v any) error {
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data after JSON value")
	}
	return nil
}
