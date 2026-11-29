package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/eventlog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm/fake"
)

// start boots the example module and the agent battery, with script as the model.
func start(t *testing.T, script llm.Provider, o ...Options) *kerneltest.Harness {
	t.Helper()
	opts := Options{}
	if len(o) > 0 {
		opts = o[0]
	}
	h := kerneltest.Start(t, example.Module(), ModuleWith(opts))
	if script != nil {
		h.K.Models.Add(llm.Endpoint{Name: "test", API: llm.Fake, Model: "script"}, script)
	}
	return h
}

// ask starts or continues a conversation as the default (anonymous owner) client.
func ask(t *testing.T, h *kerneltest.Harness, thread id.ID, text string) {
	t.Helper()
	h.MustDo(t, "agent.ask.v1", map[string]any{"thread_id": thread, "text": text})
}

// waitFor polls a thread until it reaches status.
func waitFor(t *testing.T, h *kerneltest.Harness, thread id.ID, status string) store.AgentThread {
	t.Helper()
	q := store.New(h.K.DB.R)
	deadline := time.Now().Add(10 * time.Second)
	for {
		th, err := q.GetThread(t.Context(), store.GetThreadParams{Tenant: identity.DefaultTenant, ID: thread})
		if err == nil && th.Status == status {
			return th
		}
		if time.Now().After(deadline) {
			t.Fatalf("thread status = %q (%v), want %q", th.Status, err, status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func calls(t *testing.T, h *kerneltest.Harness, thread id.ID) []store.AgentCall {
	t.Helper()
	cs, err := store.New(h.K.DB.R).ListCalls(t.Context(), store.ListCallsParams{Tenant: identity.DefaultTenant, ThreadID: thread})
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// events reads every event in the log.
func events(t *testing.T, h *kerneltest.Harness) []catalog.Envelope {
	t.Helper()
	envs, err := h.K.Events.Read(t.Context(), eventlog.TenantFilter(identity.DefaultTenant), 1, h.K.Projector.Seq())
	if err != nil {
		t.Fatal(err)
	}
	return envs
}

func notesPage(t *testing.T, h *kerneltest.Harness) string {
	t.Helper()
	_, body := h.Page(t, "/example")
	return body
}

func TestAssistantWorksTheAppAsTheUser(t *testing.T) {
	script := fake.NewScript(fake.Call("notes_create_v1", map[string]any{"title": "Buy milk"}), fake.Say("Added it."))
	h := start(t, script)
	thread := id.New()
	ask(t, h, thread, "Remind me to buy milk")
	waitFor(t, h, thread, StatusIdle)

	if !strings.Contains(notesPage(t, h), "Buy milk") {
		t.Fatal("the note wasn't created")
	}
	// The change is the user's, marked as made by the assistant.
	var created *catalog.Envelope
	for _, e := range events(t, h) {
		if e.Name == "notes.created.v1" {
			created = &e
		}
	}
	if created == nil || created.Actor != "anonymous" || created.Agent != "assistant" {
		t.Fatalf("created = %+v, want actor anonymous, agent assistant", created)
	}
	// The model was offered the catalog's agent tools and nothing else, and heard the result.
	reqs := script.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d model requests, want 2", len(reqs))
	}
	var names []string
	for _, tl := range reqs[0].Tools {
		names = append(names, tl.Name)
	}
	for _, want := range []string{"notes_create_v1", "notes_delete_v1", "notes_find_v1", "notes_show_v1"} {
		if !slices.Contains(names, want) {
			t.Errorf("tools %v lack %s", names, want)
		}
	}
	for _, never := range []string{"agent_ask_v1", "agent_record_v1"} {
		if slices.Contains(names, never) {
			t.Errorf("tools %v include %s", names, never)
		}
	}
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	if last.Role != llm.ToolResult || last.Error || !strings.Contains(last.Text, `"ok":true`) || !strings.Contains(last.Text, "notes.created.v1") {
		t.Fatalf("tool result = %+v", last)
	}
	_, page := h.Page(t, Path+"/"+thread.String())
	if !strings.Contains(page, "Added it.") || !strings.Contains(page, "Remind me to buy milk") {
		t.Fatal("the conversation page doesn't show the transcript")
	}
}

func TestToolErrorsGoBackToTheModel(t *testing.T) {
	script := fake.NewScript(fake.Call("notes_create_v1", map[string]any{"title": ""}), fake.Say("Sorry."))
	h := start(t, script)
	thread := id.New()
	ask(t, h, thread, "Add an empty note")
	waitFor(t, h, thread, StatusIdle)
	last := script.Requests()[1].Messages
	res := last[len(last)-1]
	if !res.Error || !strings.Contains(res.Text, `"code":"invalid"`) || !strings.Contains(res.Text, `"title"`) {
		t.Fatalf("tool result = %+v, want the validation error", res)
	}
}

func TestConfirmToolsWaitForApproval(t *testing.T) {
	script := fake.NewScript()
	h := start(t, script)
	note := id.New()
	h.MustDo(t, "notes.create.v1", map[string]any{"note_id": note, "title": "Old"})
	script.Then(fake.Call("notes_delete_v1", map[string]any{"note_id": note}), fake.Say("Deleted."))

	thread := id.New()
	ask(t, h, thread, "Delete Old")
	waitFor(t, h, thread, StatusWaiting)
	cs := calls(t, h, thread)
	if len(cs) != 1 || cs[0].State != CallProposed {
		t.Fatalf("calls = %+v, want one proposal", cs)
	}
	if !strings.Contains(notesPage(t, h), "Old") {
		t.Fatal("a proposal ran before it was approved")
	}
	if _, page := h.Page(t, Path+"/"+thread.String()); !strings.Contains(page, "Approve") {
		t.Fatal("the page doesn't offer the decision")
	}

	h.MustDo(t, "agent.decide.v1", map[string]any{"thread_id": thread, "call_id": cs[0].ID, "approve": true})
	waitFor(t, h, thread, StatusIdle)
	if strings.Contains(notesPage(t, h), "Old") {
		t.Fatal("the approved proposal didn't run")
	}
	if r := h.Do(t, "agent.decide.v1", map[string]any{"thread_id": thread, "call_id": cs[0].ID, "approve": false}); r.Status != http.StatusConflict {
		t.Fatalf("deciding twice: %d, want 409", r.Status)
	}
}

func TestDeclinedProposalsTellTheModel(t *testing.T) {
	script := fake.NewScript()
	h := start(t, script)
	note := id.New()
	h.MustDo(t, "notes.create.v1", map[string]any{"note_id": note, "title": "Keep"})
	script.Then(fake.Call("notes_delete_v1", map[string]any{"note_id": note}), fake.Say("OK, kept it."))

	thread := id.New()
	ask(t, h, thread, "Delete Keep")
	waitFor(t, h, thread, StatusWaiting)
	h.MustDo(t, "agent.decide.v1", map[string]any{"thread_id": thread, "call_id": calls(t, h, thread)[0].ID, "approve": false})
	waitFor(t, h, thread, StatusIdle)
	if !strings.Contains(notesPage(t, h), "Keep") {
		t.Fatal("a declined proposal ran")
	}
	msgs := script.Requests()[1].Messages
	if res := msgs[len(msgs)-1]; !res.Error || !strings.Contains(res.Text, "declined") {
		t.Fatalf("result = %+v, want declined", res)
	}
}

func TestAskingAgainDeclinesWhatsWaiting(t *testing.T) {
	script := fake.NewScript()
	h := start(t, script)
	note := id.New()
	h.MustDo(t, "notes.create.v1", map[string]any{"note_id": note, "title": "Keep"})
	script.Then(fake.Call("notes_delete_v1", map[string]any{"note_id": note}), fake.Say("Never mind then."))
	thread := id.New()
	ask(t, h, thread, "Delete Keep")
	waitFor(t, h, thread, StatusWaiting)
	ask(t, h, thread, "Actually, don't")
	waitFor(t, h, thread, StatusIdle)
	if cs := calls(t, h, thread); cs[0].State != CallDeclined {
		t.Fatalf("call = %s, want declined", cs[0].State)
	}
	// The model sees the call answered (declined) before the new question.
	msgs := script.Requests()[1].Messages
	if n := len(msgs); msgs[n-2].Role != llm.ToolResult || msgs[n-1].Text != "Actually, don't" {
		t.Fatalf("messages = %+v", msgs)
	}
}

func TestStopEndsARunAtOnce(t *testing.T) {
	script := fake.NewScript(fake.Say("too late"))
	script.Gate = make(chan struct{})
	h := start(t, script)
	thread := id.New()
	ask(t, h, thread, "Think hard")
	waitFor(t, h, thread, StatusRunning)
	if r := h.Do(t, "agent.ask.v1", map[string]any{"thread_id": thread, "text": "and?"}); r.Status != http.StatusConflict {
		t.Fatalf("asking while running: %d, want 409", r.Status)
	}
	h.MustDo(t, "agent.stop.v1", map[string]any{"thread_id": thread})
	waitFor(t, h, thread, StatusIdle)
	close(script.Gate) // if the step weren't cancelled, it would reply now
	time.Sleep(200 * time.Millisecond)
	items, _ := store.New(h.K.DB.R).ListItems(t.Context(), store.ListItemsParams{Tenant: identity.DefaultTenant, ThreadID: thread})
	if len(items) != 2 || items[1].Kind != "note" || items[1].Detail != EndStopped {
		t.Fatalf("items = %+v, want the question and a stop", items)
	}
}

func TestFailedRunsExplainAndRetry(t *testing.T) {
	script := fake.NewScript(
		fake.Turn{Err: &llm.Error{Endpoint: "test", Status: 401, Message: "bad key"}},
		fake.Say("Back."),
	)
	h := start(t, script)
	thread := id.New()
	ask(t, h, thread, "Hello")
	waitFor(t, h, thread, StatusFailed)
	if _, page := h.Page(t, Path+"/"+thread.String()); !strings.Contains(page, "refused the API key") || !strings.Contains(page, "Try again") {
		t.Fatal("the failure isn't explained, or can't be retried")
	}
	h.MustDo(t, "agent.retry.v1", map[string]any{"thread_id": thread})
	waitFor(t, h, thread, StatusIdle)
	if _, page := h.Page(t, Path+"/"+thread.String()); !strings.Contains(page, "Back.") {
		t.Fatal("the retry didn't reply")
	}
}

func TestRunsStopAfterMaxSteps(t *testing.T) {
	loop := llm.ProviderFunc(func(ctx context.Context, r llm.Request) iter.Seq2[llm.Chunk, error] {
		return fake.NewScript(fake.Call("notes_find_v1", map[string]any{})).Stream(ctx, r)
	})
	h := start(t, loop, Options{MaxSteps: 3})
	thread := id.New()
	ask(t, h, thread, "Loop")
	waitFor(t, h, thread, StatusIdle)
	if n := len(calls(t, h, thread)); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}
	if _, page := h.Page(t, Path+"/"+thread.String()); !strings.Contains(page, "Stopped after 3 steps") {
		t.Fatal("the limit isn't explained")
	}
}

func TestNoModelIsExplained(t *testing.T) {
	h := start(t, nil)
	r := h.Do(t, "agent.ask.v1", map[string]any{"thread_id": id.New(), "text": "hi"})
	if r.Status != http.StatusConflict || !strings.Contains(string(r.Error), "No model is connected") {
		t.Fatalf("%d %s", r.Status, r.Error)
	}
}

func TestRepliesStreamToTheOwner(t *testing.T) {
	h := start(t, fake.NewScript(fake.Say("Hello there, friend.")))
	s := h.Stream(t, "", "", Channel)
	thread := id.New()
	ask(t, h, thread, "Hi")
	deadline := time.Now().Add(5 * time.Second)
	var drafts, settled bool
	for !settled && time.Now().Before(deadline) {
		m := s.Next(t)
		if strings.Contains(m.Data, `hx-target="#draft-`+thread.String()+`" hx-swap="beforeend"`) {
			drafts = true
		}
		if strings.Contains(m.Data, "agent-reply") && strings.Contains(m.Data, "Hello there, friend.") {
			settled = true
		}
	}
	if !drafts || !settled {
		t.Fatalf("drafts %v, reply %v", drafts, settled)
	}
}

// ---- MCP ----

type mcpClient struct {
	t   *testing.T
	url string
	key string
	n   int
}

func (c *mcpClient) call(method string, params any) (int, map[string]any) {
	c.t.Helper()
	c.n++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.n, "method": method, "params": params})
	req, _ := http.NewRequestWithContext(c.t.Context(), http.MethodPost, c.url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return resp.StatusCode, out
}

func (c *mcpClient) tool(name string, args any) map[string]any {
	c.t.Helper()
	status, out := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	if status != http.StatusOK || out["result"] == nil {
		c.t.Fatalf("tools/call %s: %d %v", name, status, out)
	}
	return out["result"].(map[string]any)
}

var keyRe = regexp.MustCompile(KeyPrefix + `[A-Z0-9]+`)

func newKey(t *testing.T, h *kerneltest.Harness, name, access string) string {
	t.Helper()
	resp := h.Client().Post(t, ConnectionsPath+"/keys", url.Values{"name": {name}, "access": {access}})
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	key := keyRe.FindString(string(body))
	if resp.StatusCode != http.StatusOK || key == "" {
		t.Fatalf("create key: %d, no key shown", resp.StatusCode)
	}
	return key
}

func TestConnectedAgentsWorkThroughMCP(t *testing.T) {
	h := start(t, nil)
	c := &mcpClient{t: t, url: h.URL + MCPPath}
	if status, _ := c.call("initialize", map[string]any{}); status != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", status)
	}
	c.key = newKey(t, h, "laptop", AccessWrite)

	_, init := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}})
	if v := init["result"].(map[string]any)["protocolVersion"]; v != "2025-06-18" {
		t.Fatalf("protocolVersion = %v", v)
	}
	_, list := c.call("tools/list", nil)
	var names []string
	for _, tl := range list["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if !slices.Contains(names, "notes_create_v1") || slices.Contains(names, "notes_show_v1") {
		t.Fatalf("tools = %v: want actions and queries, but no views", names)
	}

	res := c.tool("notes_create_v1", map[string]any{"title": "From MCP"})
	if res["isError"] != false || !strings.Contains(notesPage(t, h), "From MCP") {
		t.Fatalf("create: %v", res)
	}
	found := c.tool("notes_find_v1", map[string]any{"text": "mcp"})
	text := found["content"].([]any)[0].(map[string]any)["text"].(string)
	var answer struct {
		Result []example.NoteInfo `json:"result"`
	}
	if err := json.Unmarshal([]byte(text), &answer); err != nil || len(answer.Result) != 1 {
		t.Fatalf("find: %s", text)
	}
	var agentName string
	for _, e := range events(t, h) {
		if e.Name == "notes.created.v1" {
			agentName = e.Agent
		}
	}
	if agentName != "mcp:laptop" {
		t.Fatalf("agent = %q, want mcp:laptop", agentName)
	}

	// Deleting needs approval: it waits in the person's conversations.
	res = c.tool("notes_delete_v1", map[string]any{"note_id": answer.Result[0].NoteID})
	if res["isError"] != false || !strings.Contains(notesPage(t, h), "From MCP") {
		t.Fatalf("delete ran without approval: %v", res)
	}
	keys, _ := store.New(h.K.DB.R).ListKeys(t.Context(), store.ListKeysParams{Tenant: identity.DefaultTenant, Actor: "anonymous"})
	thread := connectionThread(keys[0])
	waitFor(t, h, thread, StatusWaiting)
	cs := calls(t, h, thread)
	if len(cs) != 1 || cs[0].Via != "mcp:laptop" {
		t.Fatalf("calls = %+v", cs)
	}
	if _, page := h.Page(t, Path+"/"+thread.String()); !strings.Contains(page, "mcp:laptop wants to:") {
		t.Fatal("the proposal isn't shown")
	}
	h.MustDo(t, "agent.decide.v1", map[string]any{"thread_id": thread, "call_id": cs[0].ID, "approve": true})
	waitFor(t, h, thread, StatusIdle)
	if strings.Contains(notesPage(t, h), "From MCP") {
		t.Fatal("the approved delete didn't run")
	}

	// Revoking a key locks its agent out at once.
	h.MustDo(t, "agent.revoke_key.v1", map[string]any{"key_id": keys[0].ID})
	if status, _ := c.call("tools/list", nil); status != http.StatusUnauthorized {
		t.Fatalf("revoked key: %d, want 401", status)
	}
}

func TestReadOnlyKeysOnlyRead(t *testing.T) {
	h := start(t, nil)
	c := &mcpClient{t: t, url: h.URL + MCPPath, key: newKey(t, h, "reader", AccessRead)}
	_, list := c.call("tools/list", nil)
	for _, tl := range list["result"].(map[string]any)["tools"].([]any) {
		if name := tl.(map[string]any)["name"].(string); !strings.HasPrefix(name, "notes_find") {
			t.Errorf("read-only key offered %s", name)
		}
	}
	if status, out := c.call("tools/call", map[string]any{"name": "notes_create_v1", "arguments": map[string]any{"title": "x"}}); status != http.StatusOK || out["error"] == nil {
		t.Fatalf("read-only create: %d %v, want an error", status, out)
	}
}

func TestMCPRefusesOtherOrigins(t *testing.T) {
	h := start(t, nil)
	key := newKey(t, h, "x", AccessRead)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, h.URL+MCPPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Origin", "http://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("%d, want 403", resp.StatusCode)
	}
}

// ---- prompt ----

func TestTrimKeepsWholeTurnsFromTheEnd(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.User, Text: strings.Repeat("a", 100)},
		{Role: llm.Assistant, Calls: []llm.Call{{ID: "1", Name: "x"}}},
		{Role: llm.ToolResult, CallID: "1", Text: strings.Repeat("r", 100)},
		{Role: llm.User, Text: "latest"},
		{Role: llm.Assistant, Text: "ok"},
	}
	if got := trim(msgs, 1000); len(got) != 5 {
		t.Fatalf("under the limit: %d messages, want all 5", len(got))
	}
	if got := trim(msgs, 50); len(got) != 2 || got[0].Text != "latest" {
		t.Fatalf("over the limit: %+v, want from the latest question", got)
	}
	if got := trim(msgs[3:4], 1); len(got) != 1 {
		t.Fatal("the latest question must always be kept")
	}
}

func TestDeletingAConversation(t *testing.T) {
	h := start(t, fake.NewScript(fake.Say("Hi.")))
	thread := id.New()
	ask(t, h, thread, "Hello")
	waitFor(t, h, thread, StatusIdle)
	resp := h.Form(t, "agent.delete_thread.v1", url.Values{"thread_id": {thread.String()}, "_next": {Path}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if _, err := store.New(h.K.DB.R).GetThread(t.Context(), store.GetThreadParams{Tenant: identity.DefaultTenant, ID: thread}); err == nil {
		t.Fatal("the conversation is still there")
	}
	if _, page := h.Page(t, Path); strings.Contains(page, "Hello") {
		t.Fatal("the list still shows it")
	}
}
