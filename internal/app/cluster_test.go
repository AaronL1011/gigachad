package app_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/app"
	"github.com/aaronl1011/bootstrap-template/internal/app/example"
	"github.com/aaronl1011/bootstrap-template/internal/modules/auth/authtest"
	"github.com/aaronl1011/bootstrap-template/internal/modules/email"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kerneltest"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
)

// cluster boots the whole app on n nodes sharing one NATS cluster (each with
// its own SQLite). extra, if set, adds modules to a node.
func cluster(t *testing.T, n int, extra func(node int) []kernel.Module) []*kerneltest.Harness {
	t.Helper()
	began := time.Now()
	hs := kerneltest.Cluster(t, n, func(i int) []kernel.Module {
		mods := example.With(app.Modules())
		if extra != nil {
			mods = append(mods, extra(i)...)
		}
		return mods
	})
	t.Logf("%d nodes up in %s", n, time.Since(began).Round(time.Millisecond))
	return hs
}

// One cluster for these tests, one after another: booting one takes seconds
// (electing JetStream's leaders), and several at once take far longer.
func TestCluster(t *testing.T) {
	gate, held := make(chan struct{}), make(chan struct{}, 1)
	// Node 0 holds back projecting a note titled "held back", as a node that's
	// a little behind would.
	stall := func(node int) []kernel.Module {
		if node != 0 {
			return nil
		}
		return []kernel.Module{kernel.ModuleFunc{ID: "stall", Fn: func(k *kernel.Kernel) error {
			projection.On(k.Projector, func(ctx context.Context, _ *sql.Tx, e catalog.Event[example.NoteCreated]) error {
				if e.Data.Title == "held back" {
					held <- struct{}{}
					<-gate
				}
				return nil
			})
			return nil
		}}}
	}
	nodes := cluster(t, 3, stall)
	a, b, c := nodes[0], nodes[1], nodes[2]
	alice, bob := a.NewClient(), c.NewClient()
	authtest.SignIn(t, alice, "alice@example.com")
	authtest.SignIn(t, bob, "bob@example.com")
	createWorkspace(t, alice, "Acme")

	// Three nodes are one app: a tab on one node sees, live, what's done on the
	// others; an invite sent from one is mailed once, and accepted on another.
	t.Run("a tab on one node sees writes from another", func(t *testing.T) {
		join(t, b, alice.On(b), bob, "bob@example.com", "member") // invited on b, accepted on c
		tab := alice.Stream(t, "", "", example.Channel)           // on a
		defer tab.Close()
		note := alice.On(b).MustDo(t, "notes.create.v1", map[string]any{"title": "written on b"})
		if m := tab.Next(t); !strings.Contains(m.Data, "written on b") {
			t.Fatalf("tab on a got %q", m.Data)
		}
		bob.MustDo(t, "notes.rename.v1", map[string]any{"note_id": note.ActionID, "title": "renamed on c"})
		if m := tab.Next(t); !strings.Contains(m.Data, "renamed on c") {
			t.Fatalf("tab on a got %q", m.Data)
		}
		// Reactors run once per cluster: one invite mail, in every node's dev mailbox.
		for i, h := range nodes {
			if n := mails(h, "bob@example.com", "tenancy.invite"); n != 1 {
				t.Errorf("node %d's mailbox has %d invites to bob, want 1", i, n)
			}
		}
	})

	// A change made on one node is seen by the next request, whichever node
	// serves it: that node first catches up to it (the seen cookie).
	t.Run("read your writes across nodes", func(t *testing.T) {
		alice.On(b).MustDo(t, "notes.create.v1", map[string]any{"title": "held back"})
		<-held
		page := make(chan string, 1)
		go func() {
			_, body := alice.Page(t, "/example") // on a, which is behind
			page <- body
		}()
		select {
		case body := <-page:
			t.Errorf("answered before catching up (has the note: %v)", strings.Contains(body, "held back"))
		case <-time.After(300 * time.Millisecond):
		}
		close(gate)
		if body := <-page; !strings.Contains(body, "held back") {
			t.Error("the page doesn't show the change")
		}
	})

	// Losing one node of three loses nothing: the others keep taking changes
	// and running reactors.
	t.Run("survives a node loss", func(t *testing.T) {
		c.Stop(t)
		began := time.Now()
		alice.MustDo(t, "notes.create.v1", map[string]any{"title": "after the loss"})
		waitPage(t, alice.On(b), "/example", "after the loss")
		alice.On(b).MustDo(t, "tenancy.invite.v1", map[string]any{"email": "carol@example.com", "role": "member"})
		for mails(a, "carol@example.com", "tenancy.invite") == 0 { // a reactor ran, wherever its consumer moved
			if time.Since(began) > 20*time.Second {
				t.Fatal("no invite mail")
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Logf("write, read and reactor after the loss: %s", time.Since(began).Round(time.Millisecond))
	})
}

func mails(h *kerneltest.Harness, to, tag string) int {
	var n int
	for _, m := range h.K.Mailer.(*email.Mailbox).Messages(to) {
		if m.Tag == tag {
			n++
		}
	}
	return n
}
