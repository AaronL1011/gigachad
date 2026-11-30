package app_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/app"
	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/modules/auth/authtest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
)

var inviteRe = regexp.MustCompile(`/invites/[0-9a-f-]{36}`)

// The M2 exit criterion, with the whole app: two users in one tenant see each
// other's edits live; a user in another tenant sees nothing, and can't touch them.
// Then the access changes take effect at once.
func TestTwoUsersShareATenantAThirdSeesNothing(t *testing.T) {
	h := kerneltest.Start(t, example.With(app.Modules())...)
	alice, bob, carol := h.NewClient(), h.NewClient(), h.NewClient()
	authtest.SignIn(t, alice, "alice@example.com")
	bobID := authtest.SignIn(t, bob, "bob@example.com")
	authtest.SignIn(t, carol, "carol@example.com")

	// A new user has no workspace yet: tenant pages send them to create one.
	resp := alice.Get(t, "/example")
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || loc != "/workspaces?next=%2Fexample" {
		t.Fatalf("no tenant: %d %s", resp.StatusCode, loc)
	}
	if r := alice.Do(t, "notes.create.v1", map[string]any{"title": "x"}); r.Status != http.StatusForbidden {
		t.Fatalf("action without a tenant: %d", r.Status)
	}
	createWorkspace(t, alice, "Acme")
	createWorkspace(t, carol, "Globex")

	// Alice invites Bob; the invite arrives by email; Bob accepts.
	alice.MustDo(t, "tenancy.invite.v1", map[string]any{"email": "Bob@Example.com", "role": "member"})
	link := inviteRe.FindString(authtest.Mail(t, h, "bob@example.com", "tenancy.invite").Text)
	if link == "" {
		t.Fatal("no invite link")
	}
	if code, body := carol.Page(t, link); code != http.StatusOK || !strings.Contains(body, "Sign in with that address") {
		t.Fatalf("someone else opened the invite: %d", code) // only the invited address may accept
	}
	if resp := carol.Post(t, link, nil); resp.StatusCode == http.StatusSeeOther {
		t.Fatal("someone else accepted the invite")
	}
	if code, body := bob.Page(t, link); code != http.StatusOK || !strings.Contains(body, "Join Acme") {
		t.Fatalf("invite page: %d", code)
	}
	if resp := bob.Post(t, link, nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("accept: %d", resp.StatusCode)
	}
	if resp := bob.Post(t, link, nil); resp.StatusCode == http.StatusSeeOther {
		t.Fatal("invite used twice")
	}

	as := alice.Stream(t, "", "", example.Channel)
	bs := bob.Stream(t, "", "", example.Channel)
	cs := carol.Stream(t, "", "", example.Channel)

	// Alice writes; Bob sees it. Bob writes; Alice sees it. Carol sees nothing.
	note := id.New()
	alice.MustDo(t, "notes.create.v1", map[string]any{"note_id": note, "title": "Acme secret"})
	if m := bs.Next(t); !strings.Contains(m.Data, "Acme secret") {
		t.Fatalf("bob got %q", m.Data)
	}
	as.Next(t)
	bob.MustDo(t, "notes.rename.v1", map[string]any{"note_id": note, "title": "Acme plan"})
	if m := as.Next(t); !strings.Contains(m.Data, "Acme plan") {
		t.Fatalf("alice got %q", m.Data)
	}
	bs.Next(t)
	cs.Quiet(t, 300*time.Millisecond)

	if _, body := bob.Page(t, "/example"); !strings.Contains(body, "Acme plan") {
		t.Fatal("bob's page lacks the note")
	}
	if _, body := carol.Page(t, "/example"); strings.Contains(body, "Acme") {
		t.Fatal("carol's page shows Acme's note")
	}
	// Carol can't reach Acme's note even by ID: in her tenant it doesn't exist.
	if r := carol.Do(t, "notes.rename.v1", map[string]any{"note_id": note, "title": "pwned"}); r.Status != http.StatusNotFound {
		t.Fatalf("cross-tenant write: %d %s", r.Status, r.Error)
	}
	// Carol's own writes stay in Globex.
	carol.MustDo(t, "notes.create.v1", map[string]any{"title": "Globex note"})
	cs.Next(t)
	as.Quiet(t, 300*time.Millisecond)

	// Presence: both Acme members have a live stream open.
	online, err := h.K.Presence.Online(t.Context(), tenantOf(t, h, alice))
	if err != nil || len(online) != 2 || !online[bobID] {
		t.Fatalf("online in Acme: %v %v", online, err)
	}

	// Demote Bob to viewer: his tab reloads at once, and his writes are refused.
	alice.MustDo(t, "tenancy.set_role.v1", map[string]any{"actor": bobID, "role": "viewer"})
	bs.Reset(t)
	if r := bob.Do(t, "notes.create.v1", map[string]any{"title": "nope"}); r.Status != http.StatusForbidden {
		t.Fatalf("viewer write: %d", r.Status)
	}
	if _, body := bob.Page(t, "/example"); !strings.Contains(body, `data-role="viewer"`) || !strings.Contains(body, "Acme plan") {
		t.Fatal("viewer can't read")
	}
	// Bob can't manage the tenant either.
	if r := bob.Do(t, "tenancy.invite.v1", map[string]any{"email": "x@example.com", "role": "owner"}); r.Status != http.StatusForbidden {
		t.Fatalf("viewer invite: %d", r.Status)
	}

	// Remove Bob: his new stream is reset and he's back to having no workspace.
	bs = bob.Stream(t, "", "", example.Channel)
	alice.MustDo(t, "tenancy.remove_member.v1", map[string]any{"actor": bobID})
	bs.Reset(t)
	if resp := bob.Get(t, "/example"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("removed member: %d", resp.StatusCode)
	}

	// The last owner can't leave.
	if r := alice.Do(t, "tenancy.leave.v1", map[string]any{}); r.Status != http.StatusUnprocessableEntity {
		t.Fatalf("last owner left: %d %s", r.Status, r.Error)
	}
}

func createWorkspace(t *testing.T, c *kerneltest.Client, name string) {
	t.Helper()
	resp := c.Post(t, "/workspaces", url.Values{"name": {name}, "next": {"/example"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/example" {
		t.Fatalf("create workspace: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if code, body := c.Page(t, "/example"); code != http.StatusOK || !strings.Contains(body, name) {
		t.Fatalf("workspace %s: %d", name, code)
	}
}

var tenantRe = regexp.MustCompile(`data-tenant="([^"]+)"`)

func tenantOf(t *testing.T, h *kerneltest.Harness, c *kerneltest.Client) string {
	t.Helper()
	_, body := c.Page(t, "/workspace")
	m := tenantRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no tenant in header")
	}
	return m[1]
}

// The offline page is cached by the service worker for every visitor, so it
// carries no one's identity.
func TestOfflinePageIsAnonymous(t *testing.T) {
	h := kerneltest.Start(t, example.With(app.Modules())...)
	alice := h.NewClient()
	authtest.SignIn(t, alice, "alice@example.com")
	createWorkspace(t, alice, "Acme")
	code, body := alice.Page(t, "/offline")
	if code != http.StatusOK || !strings.Contains(body, "You’re offline") {
		t.Fatalf("offline page: %d", code)
	}
	if strings.Contains(body, "data-scope") || strings.Contains(body, "data-role") || strings.Contains(body, "alice@") {
		t.Fatal("the offline page names the user")
	}
	if _, home := alice.Page(t, "/example"); !strings.Contains(home, "data-scope=") {
		t.Fatal("pages carry data-scope")
	}
}
