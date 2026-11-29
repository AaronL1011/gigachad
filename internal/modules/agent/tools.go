package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/aaronl1011/bootstrap-template/internal/platform/action"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/codegen"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
)

// Tool is a catalog action or query as agents see it. The catalog is the only
// source of tools, so an agent can do exactly what the app's own UI can, through
// the same authorization and validation, and nothing else.
type Tool struct {
	Name     string // catalog name, e.g. notes.create.v1
	Wire     string // name on the wire: notes_create_v1 (models allow [a-zA-Z0-9_-] only)
	Doc      string
	Autonomy catalog.Autonomy
	Query    bool
	View     bool // a query that answers with UI (a templ.Component), shown in the conversation
	Schema   json.RawMessage
}

// Proposed is the tool as it is where every change is proposed (a routine's
// run): an action needs approval, whatever its autonomy.
func (t *Tool) Proposed() *Tool {
	if t.Query || t.Autonomy == catalog.Confirm {
		return t
	}
	p := *t
	p.Autonomy = catalog.Confirm
	return &p
}

// Description is what the model reads.
func (t *Tool) Description() string {
	d := t.Doc
	if d == "" {
		d = t.Name
	}
	switch {
	case t.View:
		return "Shows the user: " + d + ". Use it to present results, rather than repeating them in text."
	case t.Autonomy == catalog.Confirm:
		return d + ". Needs the user's approval: calling it proposes it, and it runs only if they approve."
	}
	return d
}

// LLM is the tool in the provider-neutral form.
func (t *Tool) LLM() llm.Tool {
	return llm.Tool{Name: t.Wire, Description: t.Description(), Schema: t.Schema}
}

var componentType = reflect.TypeFor[templ.Component]()

// toolbox derives tools from the catalog once every module has registered.
type toolbox struct {
	cat  *catalog.Catalog
	d    *action.Dispatcher
	log  *slog.Logger
	once sync.Once
	all  []*Tool
	wire map[string]*Tool
	err  error
}

// MaxResult bounds what a tool result tells the model (bytes of JSON).
const MaxResult = 16 << 10

func (tb *toolbox) load() error {
	tb.once.Do(func() {
		tb.wire = map[string]*Tool{}
		add := func(name, doc string, a catalog.Autonomy, query, view bool, typ reflect.Type) {
			s, err := codegen.SchemaOf(typ)
			if err != nil {
				tb.err = fmt.Errorf("agent: tool %s: %w", name, err)
				return
			}
			b, _ := json.Marshal(s)
			t := &Tool{Name: name, Wire: strings.ReplaceAll(name, ".", "_"), Doc: doc, Autonomy: a, Query: query, View: view, Schema: b}
			if prev, dup := tb.wire[t.Wire]; dup {
				tb.err = fmt.Errorf("agent: %s and %s have the same tool name %s", prev.Name, name, t.Wire)
				return
			}
			tb.wire[t.Wire] = t
			tb.all = append(tb.all, t)
		}
		for _, a := range tb.cat.Actions() {
			if a.Agent != catalog.Never && !a.Internal {
				add(a.Name, a.Doc, a.Agent, false, false, a.Type)
			}
		}
		for _, q := range tb.cat.Queries() {
			if q.Agent != catalog.Never {
				add(q.Name, q.Doc, q.Agent, true, q.Result == componentType || q.Result.Implements(componentType), q.Type)
			}
		}
	})
	return tb.err
}

// For lists the tools who may use: what their role allows, narrowed by the
// connection's access (AccessRead: queries only). ui says whether results can be
// shown (views need a conversation to appear in).
func (tb *toolbox) For(who identity.Principal, access string, ui bool) []*Tool {
	if tb.load() != nil {
		return nil
	}
	var out []*Tool
	for _, t := range tb.all {
		switch {
		case t.View && !ui:
		case !t.Query && access == AccessRead:
		case tb.authorize(t, who) != nil:
		default:
			out = append(out, t)
		}
	}
	return out
}

func (tb *toolbox) authorize(t *Tool, who identity.Principal) error {
	if t.Query {
		q, _ := tb.cat.LookupQuery(t.Name)
		return q.Authorize(who)
	}
	a, _ := tb.cat.LookupAction(t.Name)
	return a.Authorize(who)
}

// Lookup finds a tool by wire or catalog name.
func (tb *toolbox) Lookup(name string) *Tool {
	if tb.load() != nil {
		return nil
	}
	return tb.wire[strings.ReplaceAll(name, ".", "_")]
}

// Run runs a call as who and says how it went, in the form the model reads.
// key makes an action idempotent: a run that's repeated (a redelivered step, a
// retried MCP request) doesn't change anything twice.
func (tb *toolbox) Run(ctx context.Context, who identity.Principal, t *Tool, key id.ID, args json.RawMessage) ToolRan {
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	switch {
	case t.View:
		if _, err := tb.Render(ctx, who, t, args); err != nil {
			return failed(ctx, tb.log, t, err)
		}
		return ok(map[string]any{"ok": true, "shown": true}, 0)
	case t.Query:
		v, err := tb.d.Query(ctx, who, t.Name, args)
		if err != nil {
			return failed(ctx, tb.log, t, err)
		}
		return ok(map[string]any{"ok": true, "result": v}, 0)
	}
	res, err := tb.d.Dispatch(ctx, action.Request{Name: t.Name, ID: key, Payload: args, Who: who})
	if err != nil {
		return failed(ctx, tb.log, t, err)
	}
	if res.Seq > 0 {
		// Whatever the model does next (a query, say) sees this change.
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = tb.d.Projector().WaitFor(wctx, res.Seq)
		cancel()
	}
	type change struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	}
	out := map[string]any{"ok": true}
	if res.Duplicate {
		out["duplicate"] = true // done before; nothing new happened
	}
	if len(res.Events) > 0 {
		cs := make([]change, len(res.Events))
		for i, e := range res.Events {
			cs[i] = change{e.Name, e.Data}
		}
		out["changes"] = cs
	} else if !res.Duplicate {
		out["changes"] = []change{} // nothing needed changing
	}
	return ok(out, res.Seq)
}

// Render renders a view tool's component for who.
func (tb *toolbox) Render(ctx context.Context, who identity.Principal, t *Tool, args json.RawMessage) (templ.Component, error) {
	v, err := tb.d.Query(ctx, who, t.Name, args)
	if err != nil {
		return nil, err
	}
	c, ok := v.(templ.Component)
	if !ok || c == nil {
		return nil, fmt.Errorf("agent: view %s rendered nothing", t.Name)
	}
	return c, nil
}

func ok(v any, seq uint64) ToolRan {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(map[string]any{"ok": false, "error": map[string]string{"message": "unreadable result: " + err.Error()}})
		return ToolRan{OK: false, Result: b}
	}
	if len(b) > MaxResult {
		b, _ = json.Marshal(map[string]any{"ok": true, "truncated": true, "result": string(b[:MaxResult])})
	}
	return ToolRan{OK: true, Result: b, Seq: seq}
}

func failed(ctx context.Context, log *slog.Logger, t *Tool, err error) ToolRan {
	e := catalog.AsError(err)
	if e.Code == catalog.CodeInternal {
		log.ErrorContext(ctx, "agent tool failed", "tool", t.Name, "err", err)
	}
	body := map[string]any{"code": e.Code, "message": e.Message}
	if len(e.Fields) > 0 {
		body["fields"] = e.Fields
	}
	b, _ := json.Marshal(map[string]any{"ok": false, "error": body})
	return ToolRan{OK: false, Result: b}
}

// declined is the result the model reads for a proposal the person declined.
var declined = json.RawMessage(`{"ok":false,"error":{"code":"declined","message":"The user declined this."}}`)

// notRun is the result for a call that never ran (the run was stopped first).
var notRun = json.RawMessage(`{"ok":false,"error":{"code":"not_run","message":"This didn't run: the user stopped you first."}}`)
