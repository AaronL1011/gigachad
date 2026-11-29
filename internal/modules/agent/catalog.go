package agent

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/jobs"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
)

// The agent's wire contract. A thread is one conversation, private to the person
// who started it. Its events are the transcript: what was asked, what the model
// replied and which tools it called, each tool's result, and every proposal and
// decision. A connected agent (MCP) gets a thread too, where its proposals wait.

// Thread kinds.
const (
	KindChat       = "chat"       // the in-app assistant
	KindConnection = "connection" // an agent connected with a key (MCP): proposals only, no model
	KindRoutine    = "routine"    // a routine's run: the assistant, unattended, proposing every change
)

// Key access levels.
const (
	AccessRead  = "read"  // queries only
	AccessWrite = "write" // queries, direct actions, and proposals for the rest
)

// ---- Actions ----

// Ask sends the assistant a message, starting the thread if it's new.
type Ask struct {
	ThreadID id.ID  `json:"thread_id" doc:"Client-chosen UUIDv7; a new ID starts a thread"`
	Text     string `json:"text" doc:"The message (1–8000 characters)"`
	Endpoint string `json:"endpoint,omitempty" doc:"Which connected model to use; empty keeps the thread's (or the default)"`
}

func (a Ask) Validate() error {
	var c catalog.Check
	c.ID("thread_id", a.ThreadID)
	c.Required("text", a.Text)
	c.MaxLen("text", a.Text, 8000)
	return c.Err()
}

// Decide approves or declines something an agent proposed.
type Decide struct {
	ThreadID id.ID  `json:"thread_id"`
	CallID   string `json:"call_id"`
	Approve  bool   `json:"approve"`
}

func (a Decide) Validate() error {
	var c catalog.Check
	c.ID("thread_id", a.ThreadID)
	c.Required("call_id", a.CallID)
	return c.Err()
}

// Stop ends the thread's current run.
type Stop struct {
	ThreadID id.ID `json:"thread_id"`
}

// Retry picks a failed run up where it stopped.
type Retry struct {
	ThreadID id.ID `json:"thread_id"`
}

// DeleteThread removes a conversation.
type DeleteThread struct {
	ThreadID id.ID `json:"thread_id"`
}

// RevokeKey disconnects an agent: its key stops working at once.
type RevokeKey struct {
	KeyID id.ID `json:"key_id"`
}

// SetRoutine creates or changes a routine: instructions the assistant follows on
// a schedule, unattended. Whatever it would change, it proposes, and the
// person decides later.
type SetRoutine struct {
	RoutineID    id.ID  `json:"routine_id" doc:"Client-chosen UUIDv7; a new ID creates a routine"`
	Name         string `json:"name" doc:"What it's called (1–60 characters)"`
	Instructions string `json:"instructions" doc:"What the assistant should do each time (1–4000 characters)"`
	Schedule     string `json:"schedule" doc:"When, as cron: minute hour day month weekday (e.g. 0 9 * * 1-5), or @hourly, @daily, @weekly"`
	Zone         string `json:"zone,omitempty" doc:"The IANA time zone the schedule is read in (default UTC)"`
}

func (a SetRoutine) Validate() error {
	var c catalog.Check
	c.ID("routine_id", a.RoutineID)
	c.Required("name", a.Name)
	c.MaxLen("name", a.Name, 60)
	c.Required("instructions", a.Instructions)
	c.MaxLen("instructions", a.Instructions, 4000)
	if _, err := a.Spec(); err != nil {
		c.Add(err.field, err.msg)
	}
	return c.Err()
}

type specError struct{ field, msg string }

// Spec is the routine's schedule.
func (a SetRoutine) Spec() (jobs.Spec, *specError) {
	loc := time.UTC
	if a.Zone != "" {
		l, err := time.LoadLocation(a.Zone)
		if err != nil || a.Zone == "Local" {
			return jobs.Spec{}, &specError{"zone", "must be a time zone such as Europe/Berlin"}
		}
		loc = l
	}
	s := strings.Join(strings.Fields(a.Schedule), " ")
	if strings.HasPrefix(s, "@every") || strings.HasPrefix(s, "@at") || len(strings.Fields(s)) == 6 {
		return jobs.Spec{}, &specError{"schedule", "must be a cron schedule (minute hour day month weekday) or @hourly, @daily, @weekly"}
	}
	spec := jobs.Cron(s).In(loc)
	if s == "" || spec.Valid() != nil {
		return jobs.Spec{}, &specError{"schedule", "must be a cron schedule (minute hour day month weekday) or @hourly, @daily, @weekly"}
	}
	return spec, nil
}

// RemoveRoutine deletes a routine. Its past runs stay, as conversations.
type RemoveRoutine struct {
	RoutineID id.ID `json:"routine_id"`
}

// RunRoutine starts a run of a routine in a new thread: now, from its page, or
// when its schedule fires.
type RunRoutine struct {
	RoutineID id.ID `json:"routine_id"`
	ThreadID  id.ID `json:"thread_id" doc:"Client-chosen UUIDv7 for the run's conversation"`
}

func (a RunRoutine) Validate() error {
	var c catalog.Check
	c.ID("thread_id", a.ThreadID)
	return c.Err()
}

// RoutineDue is the job a routine's schedule fires.
type RoutineDue struct {
	RoutineID id.ID `json:"routine_id"`
}

// Record is how the runner writes a step into a thread (internal). After is the
// thread version the step was computed from, so a step that lost a race (a stop,
// a duplicate delivery) records nothing.
type Record struct {
	ThreadID  id.ID      `json:"thread_id"`
	After     uint64     `json:"after"`
	Reply     *Replied   `json:"reply,omitempty"`
	Results   []ToolRan  `json:"results,omitempty"`
	Proposals []Proposed `json:"proposals,omitempty"`
	End       *RunEnded  `json:"end,omitempty"`
}

// Propose files a connected agent's proposal in its thread, starting the thread
// with the first one (internal: the MCP endpoint calls it).
type Propose struct {
	ThreadID id.ID    `json:"thread_id"`
	Title    string   `json:"title"`
	Proposal Proposed `json:"proposal"`
}

// AddKey stores a new connection key (internal: the page that creates it shows
// the secret once; only its hash is recorded).
type AddKey struct {
	KeyID  id.ID  `json:"key_id"`
	Name   string `json:"name"`
	Hash   string `json:"hash"`
	Prefix string `json:"prefix"`
	Access string `json:"access"`
}

func (a AddKey) Validate() error {
	var c catalog.Check
	c.ID("key_id", a.KeyID)
	c.Required("name", a.Name)
	c.MaxLen("name", a.Name, 60)
	if a.Access != AccessRead && a.Access != AccessWrite {
		c.Add("access", "must be read or write")
	}
	return c.Err()
}

// ---- Events ----

type ThreadStarted struct {
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Endpoint string `json:"endpoint,omitempty"`
	Routine  id.ID  `json:"routine,omitzero"` // the routine this is a run of
}

type Asked struct {
	Text     string `json:"text"`
	Endpoint string `json:"endpoint,omitempty"`
}

// Replied is one model turn: text, and the tools it asked to run.
type Replied struct {
	Text     string     `json:"text"`
	Calls    []ToolCall `json:"calls,omitempty"`
	Endpoint string     `json:"endpoint"`
	Model    string     `json:"model"`
	Usage    llm.Usage  `json:"usage"`
	Took     Millis     `json:"took_ms"`
	Stop     string     `json:"stop,omitempty"`
}

// Millis is a duration in whole milliseconds.
type Millis int64

// Ms converts a duration.
func Ms(d time.Duration) Millis { return Millis(d.Milliseconds()) }

// ToolCall is a model asking to run a tool (a catalog action or query).
type ToolCall struct {
	ID   string          `json:"id"`
	Tool string          `json:"tool"` // the catalog name, e.g. notes.create.v1
	Args json.RawMessage `json:"args"`
}

// ToolRan is a tool's result.
type ToolRan struct {
	CallID string          `json:"call_id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"` // what the model is told (JSON)
	Seq    uint64          `json:"seq,omitempty"`    // the log position of an action's change
}

// Proposed is an agent asking the person to approve a tool call.
type Proposed struct {
	CallID string          `json:"call_id"`
	Tool   string          `json:"tool"`
	Args   json.RawMessage `json:"args"`
	Via    string          `json:"via,omitempty"` // the agent that asked, if not the assistant
}

type Decided struct {
	CallID  string `json:"call_id"`
	Approve bool   `json:"approve"`
	Auto    bool   `json:"auto,omitempty"` // declined because the person moved on (asked something else)
}

// Run end states.
const (
	EndDone    = "done"
	EndStopped = "stopped"
	EndFailed  = "failed"
	EndLimit   = "limit" // too many steps without finishing
)

type RunEnded struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type RunRetried struct{}

type ThreadDeleted struct{}

type KeyAdded struct {
	Name   string `json:"name"`
	Hash   string `json:"hash"` // SHA-256 of the secret, hex
	Prefix string `json:"prefix"`
	Access string `json:"access"`
}

type KeyRevoked struct{}

type RoutineSet struct {
	Name         string `json:"name"`
	Instructions string `json:"instructions"`
	Schedule     string `json:"schedule"`
	Zone         string `json:"zone,omitempty"`
}

type RoutineRemoved struct{}

func register(c *catalog.Catalog, h *handlers) {
	readers := catalog.Allow(identity.Readers...)
	catalog.DefineAction(c, "agent.ask.v1", h.ask, readers, catalog.Doc("Ask the assistant something"),
		catalog.RateLimit(30, time.Minute))
	catalog.DefineAction(c, "agent.decide.v1", h.decide, readers, catalog.Doc("Approve or decline what an agent proposed"))
	catalog.DefineAction(c, "agent.stop.v1", h.stop, readers, catalog.Doc("Stop the assistant"))
	catalog.DefineAction(c, "agent.retry.v1", h.retry, readers, catalog.Doc("Try a failed run again"))
	catalog.DefineAction(c, "agent.delete_thread.v1", h.deleteThread, readers, catalog.Doc("Delete a conversation"))
	catalog.DefineAction(c, "agent.revoke_key.v1", h.revokeKey, readers, catalog.Doc("Disconnect an agent"),
		catalog.Success("Disconnected"))
	catalog.DefineAction(c, "agent.set_routine.v1", h.setRoutine, readers, catalog.Doc("Create or change a routine"),
		catalog.Success("Routine saved"))
	catalog.DefineAction(c, "agent.remove_routine.v1", h.removeRoutine, readers, catalog.Doc("Delete a routine"),
		catalog.Success("Routine deleted"))
	catalog.DefineAction(c, "agent.run_routine.v1", h.runRoutine, readers, catalog.Doc("Run a routine now"),
		catalog.RateLimit(30, time.Minute))
	catalog.DefineAction(c, "agent.record.v1", h.record, catalog.Internal())
	catalog.DefineAction(c, "agent.propose.v1", h.propose, catalog.Internal())
	catalog.DefineAction(c, "agent.add_key.v1", h.addKey, catalog.Internal())

	catalog.DefineEvent[ThreadStarted](c, "agent.thread_started.v1")
	catalog.DefineEvent[Asked](c, "agent.asked.v1")
	catalog.DefineEvent[Replied](c, "agent.replied.v1")
	catalog.DefineEvent[ToolRan](c, "agent.tool_ran.v1")
	catalog.DefineEvent[Proposed](c, "agent.proposed.v1")
	catalog.DefineEvent[Decided](c, "agent.decided.v1")
	catalog.DefineEvent[RunEnded](c, "agent.run_ended.v1")
	catalog.DefineEvent[RunRetried](c, "agent.run_retried.v1")
	catalog.DefineEvent[ThreadDeleted](c, "agent.thread_deleted.v1")
	catalog.DefineEvent[KeyAdded](c, "agent.key_added.v1")
	catalog.DefineEvent[KeyRevoked](c, "agent.key_revoked.v1")
	catalog.DefineEvent[RoutineSet](c, "agent.routine_set.v1")
	catalog.DefineEvent[RoutineRemoved](c, "agent.routine_removed.v1")
}
