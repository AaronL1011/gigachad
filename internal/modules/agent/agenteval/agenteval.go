// Package agenteval checks how well a real model works this app: each Case asks
// the assistant something, as a member of a fresh workspace, and checks what it
// did. Run them with `make eval`, against whichever endpoint APP_LLM_* names:
//
//	APP_LLM_URL=ollama APP_LLM_MODEL=qwen3:8b make eval
//
// Models vary, so evals are measurements, not unit tests: they report what
// each case cost (steps, tokens, time), and a module's evals live beside it, in
// eval_test.go files built with the eval tag.
package agenteval

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent"
	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
)

// Case is one scenario.
type Case struct {
	Name    string
	Setup   func(t *testing.T, h *kerneltest.Harness) // seed data (as the anonymous owner)
	Ask     []string                                  // what the person says, turn by turn
	Approve bool                                      // approve proposals (default: decline them)
	Check   func(t *testing.T, h *kerneltest.Harness, r Result)
}

// Result is what a case's conversation did.
type Result struct {
	Thread    id.ID
	Reply     string   // the last thing the assistant said
	Tools     []string // every tool it called, in order (catalog names)
	Proposals int
	Steps     int // model turns
	TokensIn  int64
	TokensOut int64
	Took      time.Duration
	Status    string
}

// Called reports whether the assistant called tool.
func (r Result) Called(tool string) bool {
	for _, t := range r.Tools {
		if t == tool {
			return true
		}
	}
	return false
}

// Timeout bounds one case.
var Timeout = 3 * time.Minute

// Run runs cases against the configured model, each in a fresh app made of mods
// (which should include agent.Module()). It skips when no model is configured.
func Run(t *testing.T, mods func() []kernel.Module, cases ...Case) {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "APP_LLM_") || strings.HasPrefix(k, "APP_AGENT_") || strings.HasSuffix(k, "_API_KEY") {
			env[k] = v
		}
	}
	if env["APP_LLM_URL"] == "" {
		t.Skip("no model to evaluate: set APP_LLM_URL and APP_LLM_MODEL (see llm.FromEnv)")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			h := kerneltest.StartWith(t, kerneltest.Options{Env: env}, mods()...)
			if c.Setup != nil {
				c.Setup(t, h)
			}
			r := converse(t, h, c)
			t.Logf("%s: %d steps, %d+%d tokens, %s, tools %v, reply %q", c.Name, r.Steps, r.TokensIn, r.TokensOut,
				r.Took.Round(time.Millisecond), r.Tools, clip(r.Reply, 160))
			if r.Status == agent.StatusFailed {
				t.Fatalf("the run failed: %s", r.Reply)
			}
			c.Check(t, h, r)
		})
	}
}

func converse(t *testing.T, h *kerneltest.Harness, c Case) Result {
	t.Helper()
	q := store.New(h.K.DB.R)
	r := Result{Thread: id.New()}
	start := time.Now()
	for _, text := range c.Ask {
		h.MustDo(t, "agent.ask.v1", map[string]any{"thread_id": r.Thread, "text": text})
		deadline := time.Now().Add(Timeout)
		for {
			th, err := q.GetThread(t.Context(), store.GetThreadParams{Tenant: identity.DefaultTenant, ID: r.Thread})
			if err == nil && (th.Status == agent.StatusIdle || th.Status == agent.StatusFailed) {
				break
			}
			if err == nil && th.Status == agent.StatusWaiting {
				decide(t, h, q, r.Thread, c.Approve)
			}
			if time.Now().After(deadline) {
				t.Fatalf("no answer within %s", Timeout)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	r.Took = time.Since(start)
	th, _ := q.GetThread(t.Context(), store.GetThreadParams{Tenant: identity.DefaultTenant, ID: r.Thread})
	r.Status, r.TokensIn, r.TokensOut = th.Status, th.TokensIn, th.TokensOut
	items, _ := q.ListItems(t.Context(), store.ListItemsParams{Tenant: identity.DefaultTenant, ThreadID: r.Thread})
	for _, it := range items {
		switch it.Kind {
		case "reply":
			r.Steps++
			if it.Text != "" {
				r.Reply = it.Text
			}
		case "note":
			r.Reply = it.Text
		}
	}
	calls, _ := q.ListCalls(t.Context(), store.ListCallsParams{Tenant: identity.DefaultTenant, ThreadID: r.Thread})
	for _, cl := range calls {
		r.Tools = append(r.Tools, cl.Tool)
		if cl.State == agent.CallDeclined || cl.State == agent.CallApproved || (cl.State == agent.CallDone && isConfirm(h, cl.Tool)) {
			r.Proposals++
		}
	}
	return r
}

func decide(t *testing.T, h *kerneltest.Harness, q *store.Queries, thread id.ID, approve bool) {
	calls, _ := q.ListCalls(t.Context(), store.ListCallsParams{Tenant: identity.DefaultTenant, ThreadID: thread})
	for _, cl := range calls {
		if cl.State == agent.CallProposed {
			h.Do(t, "agent.decide.v1", map[string]any{"thread_id": thread, "call_id": cl.ID, "approve": approve})
		}
	}
}

func isConfirm(h *kerneltest.Harness, tool string) bool {
	a, ok := h.K.Catalog.LookupAction(tool)
	return ok && a.Agent == catalog.Confirm
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
