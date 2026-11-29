package agent

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/action"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/jobs"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm/fake"
)

// scheduled reports whether a routine's schedule is set in JetStream.
func scheduled(t *testing.T, h *kerneltest.Harness) bool {
	t.Helper()
	s, err := h.K.Bus.JS.Stream(t.Context(), jobs.StreamName)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(t.Context(), jetstream.WithSubjectFilter("jobs.sched.agent.routine_due.v1.>"))
	if err != nil {
		t.Fatal(err)
	}
	return len(info.State.Subjects) > 0
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

// A routine runs unattended, so it proposes every change, even one an agent
// may otherwise make directly, and reads freely.
func TestRoutinesProposeEveryChange(t *testing.T) {
	script := fake.NewScript(
		fake.Call("notes_find_v1", map[string]any{}),
		fake.Call("notes_create_v1", map[string]any{"title": "Water the plants"}),
		fake.Say("Found nothing due; proposed a note."),
	)
	h := start(t, script)
	routine := id.New()
	h.MustDo(t, "agent.set_routine.v1", map[string]any{
		"routine_id": routine, "name": "Morning check", "instructions": "Check the notes and add what's missing.",
		"schedule": "0 9 * * 1-5", "zone": "Europe/Berlin",
	})
	eventually(t, "the schedule wasn't set", func() bool { return scheduled(t, h) })

	// The schedule firing is this job (cron can't fire within a test).
	job, err := h.K.Jobs.Enqueue(t.Context(), RoutineDue{RoutineID: routine}, jobs.Tenant(identity.DefaultTenant))
	if err != nil {
		t.Fatal(err)
	}
	thread := id.Derive("agent.routine.run", job.String())
	eventually(t, "the routine didn't run", func() bool {
		_, err := store.New(h.K.DB.R).GetThread(t.Context(), store.GetThreadParams{Tenant: identity.DefaultTenant, ID: thread})
		return err == nil
	})
	th := waitFor(t, h, thread, StatusWaiting)
	if th.Kind != KindRoutine || th.Title != "Morning check" || th.Actor != "anonymous" {
		t.Fatalf("thread = %+v", th)
	}
	cs := calls(t, h, thread)
	if len(cs) != 2 || cs[0].State != CallDone || cs[1].State != CallProposed {
		t.Fatalf("calls = %+v, want the query run and the change proposed", cs)
	}
	if strings.Contains(notesPage(t, h), "Water the plants") {
		t.Fatal("a routine changed something without approval")
	}
	// The model was told so.
	req := script.Requests()[0]
	if !strings.Contains(req.System, "Nobody is watching") || req.Messages[0].Text != "Check the notes and add what's missing." {
		t.Fatalf("request = %+v", req)
	}
	for _, tl := range req.Tools {
		if tl.Name == "notes_create_v1" && !strings.Contains(tl.Description, "Needs the user's approval") {
			t.Fatalf("create: %q", tl.Description)
		}
	}

	h.MustDo(t, "agent.decide.v1", map[string]any{"thread_id": thread, "call_id": cs[1].ID, "approve": true})
	waitFor(t, h, thread, StatusIdle)
	if !strings.Contains(notesPage(t, h), "Water the plants") {
		t.Fatal("the approved proposal didn't run")
	}
	_, page := h.Page(t, RoutinesPath)
	if !strings.Contains(page, "Weekdays at 9:00 (Europe/Berlin)") || !strings.Contains(page, Path+"/"+thread.String()) {
		t.Fatal("the routines page doesn't show the routine and its last run")
	}

	h.MustDo(t, "agent.remove_routine.v1", map[string]any{"routine_id": routine})
	eventually(t, "the schedule outlived the routine", func() bool { return !scheduled(t, h) })
}

func TestRunARoutineNow(t *testing.T) {
	h := start(t, fake.NewScript(fake.Say("All tidy.")))
	routine, thread := id.New(), id.New()
	h.MustDo(t, "agent.set_routine.v1", map[string]any{
		"routine_id": routine, "name": "Tidy", "instructions": "Tidy up.", "schedule": "@daily",
	})
	h.MustDo(t, "agent.run_routine.v1", map[string]any{"routine_id": routine, "thread_id": thread})
	waitFor(t, h, thread, StatusIdle)
	if _, page := h.Page(t, Path+"/"+thread.String()); !strings.Contains(page, "All tidy.") || !strings.Contains(page, "Routine") {
		t.Fatal("the run's conversation is missing")
	}
	// Someone else can't run, change or delete it: to them it doesn't exist.
	bob := identity.Principal{Actor: "bob", Tenant: identity.DefaultTenant, Role: identity.Owner}
	for _, v := range []any{
		RunRoutine{RoutineID: routine, ThreadID: id.New()},
		SetRoutine{RoutineID: routine, Name: "Mine now", Instructions: "x", Schedule: "@hourly"},
	} {
		if _, err := h.K.Actions.Dispatch(t.Context(), action.Request{Value: v, Who: bob}); err == nil {
			t.Fatalf("%T on someone else's routine worked", v)
		}
	}
	if _, err := h.K.Actions.Dispatch(t.Context(), action.Request{Value: RemoveRoutine{RoutineID: routine}, Who: bob}); err != nil {
		t.Fatal(err)
	}
	if rt, err := store.New(h.K.DB.R).GetRoutine(t.Context(), store.GetRoutineParams{Tenant: identity.DefaultTenant, ID: routine}); err != nil || rt.Name != "Tidy" {
		t.Fatalf("routine = %+v, %v", rt, err)
	}
}

func TestRoutineSchedulesAreChecked(t *testing.T) {
	h := start(t, nil)
	for _, c := range []struct{ schedule, zone string }{
		{"every morning", ""},
		{"0 25 * * *", ""},
		{"@every 1s", ""},     // cron only: no tight loops
		{"0 0 9 * * *", ""},   // seconds aren't offered
		{"0 9 * * *", "Mars"}, // no such zone
		{"0 9 * * *", "Local"},
	} {
		r := h.Do(t, "agent.set_routine.v1", map[string]any{
			"routine_id": id.New(), "name": "x", "instructions": "y", "schedule": c.schedule, "zone": c.zone,
		})
		if r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%q in %q: %d, want 422", c.schedule, c.zone, r.Status)
		}
	}
}
