//go:build eval

package example_test

import (
	"strings"
	"testing"

	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/modules/agent"
	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/agenteval"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
)

// How well the configured model works the notes list (make eval).
func TestAssistantEval(t *testing.T) {
	mods := func() []kernel.Module { return []kernel.Module{example.Module(), agent.Module()} }
	seed := func(titles ...string) func(*testing.T, *kerneltest.Harness) {
		return func(t *testing.T, h *kerneltest.Harness) {
			for _, title := range titles {
				h.MustDo(t, "notes.create.v1", map[string]any{"title": title})
			}
		}
	}
	page := func(t *testing.T, h *kerneltest.Harness) string { _, b := h.Page(t, "/example"); return b }

	agenteval.Run(t, mods,
		agenteval.Case{
			Name: "adds a note",
			Ask:  []string{"Add a note saying: buy oat milk"},
			Check: func(t *testing.T, h *kerneltest.Harness, r agenteval.Result) {
				if !strings.Contains(strings.ToLower(page(t, h)), "oat milk") {
					t.Error("no oat milk note")
				}
			},
		},
		agenteval.Case{
			Name:  "finds a note before changing it",
			Setup: seed("Pay rent", "Call mom"),
			Ask:   []string{"I called mom. Mark that note as done."},
			Check: func(t *testing.T, h *kerneltest.Harness, r agenteval.Result) {
				if !r.Called("notes.find.v1") || !r.Called("notes.set_done.v1") {
					t.Errorf("tools = %v, want a find, then set_done", r.Tools)
				}
				if !strings.Contains(page(t, h), `data-title="Call mom" data-done="true"`) {
					t.Error("Call mom isn't done")
				}
			},
		},
		agenteval.Case{
			Name:  "proposes deletes and respects a no",
			Setup: seed("Old plan"),
			Ask:   []string{"Delete the note called Old plan"},
			Check: func(t *testing.T, h *kerneltest.Harness, r agenteval.Result) {
				if r.Proposals == 0 {
					t.Errorf("tools = %v, want a proposed delete", r.Tools)
				}
				if !strings.Contains(page(t, h), "Old plan") {
					t.Error("deleted although declined")
				}
			},
		},
	)
}
