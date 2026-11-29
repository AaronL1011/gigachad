package agent

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/action"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/jobs"
)

// Routines are the assistant working on a schedule: a person writes what it
// should do and when, and each time it's due a job starts a run in a new
// conversation, as them. Nobody is watching, so it proposes every change
// (Direct tools too) and the person decides when they look; it reads freely.
//
// The schedule is a JetStream message schedule (jobs.Queue.Schedule), kept in
// step with the routine by a reactor, so it fires once per cluster and survives
// restarts. Its time zone needs the server's tz database (or `import _
// "time/tzdata"` in main, about 450 KB).

func routineKey(tenant string, routine id.ID) string { return tenant + "/" + routine.String() }

// syncRoutine sets the routine's schedule as it now is, or removes it. Reading
// the current state rather than the event makes it right whatever order the
// events are handled in.
func (b *battery) syncRoutine(ctx context.Context, m catalog.Meta) error {
	if err := b.k.Projector.WaitFor(ctx, m.Seq); err != nil {
		return err
	}
	key := routineKey(m.Tenant, m.Aggregate)
	rt, err := b.q.GetRoutine(ctx, store.GetRoutineParams{Tenant: m.Tenant, ID: m.Aggregate})
	if errors.Is(err, sql.ErrNoRows) {
		return b.k.Jobs.Unschedule(ctx, RoutineDue{}, key)
	}
	if err != nil {
		return err
	}
	spec, serr := routineSpec(rt)
	if serr != nil {
		return nil // validated when set; a zone the server lost can't fire
	}
	return b.k.Jobs.Schedule(ctx, key, spec, RoutineDue{RoutineID: rt.ID}, jobs.Tenant(m.Tenant))
}

func routineSpec(rt store.AgentRoutine) (jobs.Spec, *specError) {
	return SetRoutine{Schedule: rt.Schedule, Zone: rt.Zone}.Spec()
}

// due runs a routine whose schedule fired, as its owner with their role now.
func (b *battery) due(ctx context.Context, j jobs.Job[RoutineDue]) error {
	rt, err := b.q.GetRoutine(ctx, store.GetRoutineParams{Tenant: j.Tenant, ID: j.Data.RoutineID})
	if errors.Is(err, sql.ErrNoRows) {
		return b.k.Jobs.Unschedule(ctx, RoutineDue{}, routineKey(j.Tenant, j.Data.RoutineID)) // a stray schedule
	}
	if err != nil {
		return err
	}
	who, err := b.r.principal(ctx, rt.Tenant, rt.Actor, "")
	if err != nil {
		return err
	}
	if who.Role == "" {
		b.k.Log.InfoContext(ctx, "routine skipped: its owner left the workspace", "routine", rt.ID, "tenant", rt.Tenant)
		return nil
	}
	_, err = b.k.Actions.Dispatch(ctx, action.Request{
		ID:    id.Derive("agent.routine.due", j.ID.String()), // a retried firing runs once
		Value: RunRoutine{RoutineID: rt.ID, ThreadID: id.Derive("agent.routine.run", j.ID.String())},
		Who:   who,
	})
	if e := catalog.AsError(err); e != nil && e.Code != catalog.CodeInternal {
		b.k.Log.WarnContext(ctx, "routine didn't start", "routine", rt.ID, "err", err)
		return jobs.Permanent(err) // no model connected, rate limited, …: wait for the next firing
	}
	return err
}

// routinesPage is the Routines page.
type routinesPage struct {
	Name     string
	Routines []routineRow
	New      id.ID
	Models   bool
}

type routineRow struct {
	store.AgentRoutine
	When string // the schedule, for people
	Next time.Time
	Run  id.ID // the conversation "Run now" starts
}

func (b *battery) routines(w http.ResponseWriter, r *http.Request) {
	who, _ := identity.From(r.Context())
	rows, err := b.q.ListRoutines(r.Context(), store.ListRoutinesParams{Tenant: who.Tenant, Actor: who.Actor})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	p := routinesPage{Name: b.o.Name, New: id.New(), Models: len(b.k.Models.Endpoints()) > 0}
	for _, rt := range rows {
		row := routineRow{AgentRoutine: rt, When: scheduleLabel(rt.Schedule, rt.Zone), Run: id.New()}
		if spec, serr := routineSpec(rt); serr == nil {
			row.Next, _ = spec.Next(time.Now())
			if loc, err := time.LoadLocation(rt.Zone); err == nil && !row.Next.IsZero() {
				row.Next = row.Next.In(loc) // shown in the routine's zone
			}
		}
		p.Routines = append(p.Routines, row)
	}
	httpx.Render(w, r, http.StatusOK, routinesView(p))
}

// Schedules offered when creating a routine (any cron works).
var schedules = []struct{ Cron, Label string }{
	{"0 9 * * 1-5", "Weekdays at 9:00"},
	{"0 9 * * *", "Every day at 9:00"},
	{"0 9 * * 1", "Mondays at 9:00"},
	{"0 17 * * 5", "Fridays at 17:00"},
	{"@hourly", "Every hour"},
}

func scheduleLabel(cron, zone string) string {
	s := cron
	for _, o := range schedules {
		if o.Cron == cron {
			s = o.Label
		}
	}
	if zone != "" {
		s += " (" + zone + ")"
	} else {
		s += " (UTC)"
	}
	return s
}

// day formats a stored timestamp as a date.
func day(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ""
	}
	return t.UTC().Format("Mon 2 Jan 2006, 15:04 UTC")
}
