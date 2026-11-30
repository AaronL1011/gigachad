package app_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/app"
	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/modules/agent"
	"github.com/aaronl1011/bootstrap-template/internal/modules/auth/authtest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm/fake"
)

// join invites guest into owner's current workspace with role, and accepts.
func join(t *testing.T, h *kerneltest.Harness, owner, guest *kerneltest.Client, email, role string) {
	t.Helper()
	owner.MustDo(t, "tenancy.invite.v1", map[string]any{"email": email, "role": role})
	link := inviteRe.FindString(authtest.Mail(t, h, email, "tenancy.invite").Text)
	if resp := guest.Post(t, link, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("accept: %d", resp.StatusCode)
	}
}

// With the whole app: a conversation is its owner's alone, and the assistant
// acts with its owner's rights, no more.
func TestTheAssistantIsPrivateAndHasOnlyItsUsersRights(t *testing.T) {
	h := kerneltest.Start(t, example.With(app.Modules())...)
	script := fake.NewScript(fake.Say("Hi Alice."))
	h.K.Models.Add(llm.Endpoint{Name: "test", API: llm.Fake, Model: "script"}, script)
	alice, bob := h.NewClient(), h.NewClient()
	authtest.SignIn(t, alice, "alice@example.com")
	authtest.SignIn(t, bob, "bob@example.com")
	createWorkspace(t, alice, "Acme")
	join(t, h, alice, bob, "bob@example.com", "viewer")

	bs := bob.Stream(t, "", "", agent.Channel)
	thread := id.New()
	alice.MustDo(t, "agent.ask.v1", map[string]any{"thread_id": thread, "text": "Hello"})
	waitPage(t, alice, agent.Path+"/"+thread.String(), "Hi Alice.")
	bs.Quiet(t, 300*time.Millisecond) // Bob's stream carries none of it

	if code, body := bob.Page(t, agent.Path+"/"+thread.String()); code == http.StatusOK && strings.Contains(body, "Hi Alice.") {
		t.Fatal("bob read alice's conversation")
	}
	for _, a := range []string{"agent.ask.v1", "agent.stop.v1", "agent.delete_thread.v1"} {
		bob.Do(t, a, map[string]any{"thread_id": thread, "text": "mine now"})
	}
	waitPage(t, alice, agent.Path+"/"+thread.String(), "Hi Alice.") // still there, unchanged
	if _, body := alice.Page(t, agent.Path+"/"+thread.String()); strings.Contains(body, "mine now") {
		t.Fatal("bob wrote into alice's conversation")
	}

	// Bob is a viewer: his assistant is offered reading tools only.
	script.Then(fake.Say("I can only look."))
	bob.MustDo(t, "agent.ask.v1", map[string]any{"thread_id": id.New(), "text": "Add a note"})
	deadline := time.Now().Add(5 * time.Second)
	for len(script.Requests()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	var tools []string
	for _, tl := range script.Requests()[1].Tools {
		tools = append(tools, tl.Name)
	}
	if !slices.Contains(tools, "notes_find_v1") || slices.Contains(tools, "notes_create_v1") {
		t.Fatalf("a viewer's tools: %v", tools)
	}
}

func waitPage(t *testing.T, c *kerneltest.Client, path, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, body := c.Page(t, path); strings.Contains(body, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never showed %q", path, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
