//go:build e2e

package e2e_test

import (
	"strings"
	"testing"

	"github.com/go-rod/rod/lib/input"

	"github.com/aaronl1011/bootstrap-template/e2e"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
)

// The M4 exit criterion: the example module works offline, and converges with
// concurrent edits.

// ready opens /example live, with the service worker in control and the page
// saved for offline use.
func ready(p *e2e.Page) *e2e.Page {
	p.Goto("/example").Live()
	p.Wait("page saved offline", func() bool {
		return p.JS(`async () => !!navigator.serviceWorker.controller && !!(await caches.match(location.href))`).Bool()
	})
	return p
}

func state(p *e2e.Page) string {
	return p.JS(`() => document.querySelector("connection-status")?.dataset.state ?? ""`).String()
}

func pendingCount(p *e2e.Page) int { return p.Count("#notes > [data-pending]") }

func rename(p *e2e.Page, note id.ID, title string) {
	p.MustElement("#title-" + note.String()).MustSelectAllText().MustInput(title)
	p.MustElement("#new-note").MustFocus() // blur → change → rename
}

func title(p *e2e.Page, note id.ID) string {
	return p.JS(`(id) => document.querySelector("#title-" + id)?.value ?? ""`, note.String()).String()
}

func done(p *e2e.Page, title string) bool {
	return p.Count(`#notes > li[data-title="`+title+`"][data-done=true]`) == 1
}

// Changes made offline show at once, survive a reload from the saved page, and
// reach everyone once the network is back.
func TestOfflineChangesSyncWhenBackOnline(t *testing.T) {
	e2e.NeedsOfflineExample(t)
	app := e2e.Start(t)
	alice := app.Member(t, "alice@example.com", "Acme")
	bob := app.Join(t, alice, "bob@example.com")
	ids := addNotes(t, alice, "one", "two", "three")
	ready(alice)
	bob.Goto("/example").Live()

	alice.Offline()
	alice.Wait("shows offline", func() bool { return state(alice) == "offline" })
	alice.MustElement("#new-note").MustInput("four").MustType(input.Enter)
	alice.Wait("new note shown", func() bool { return order(alice) == "one,two,three,four" })
	if alice.JS(`() => document.querySelector("#new-note").value`).String() != "" {
		t.Fatal("the form wasn't reset")
	}
	rename(alice, ids[0], "uno")
	alice.Click(`#notes > li[data-title="two"] button[aria-label="Done"]`)
	alice.Click(`#notes > li[data-title="three"] button[aria-label="Delete"]`)
	alice.MustElement(`#notes > li[data-title="four"] [data-handle]`).MustFocus()
	alice.KeyActions().Type(input.Space, input.ArrowUp, input.ArrowUp, input.Space).MustDo()
	alice.Wait("all shown", func() bool { return order(alice) == "four,uno,two" && done(alice, "two") })
	if n := pendingCount(alice); n != 4 {
		t.Fatalf("pending rows = %d, want 4 (four, uno, two, and three hidden)", n)
	}

	// Offline and reloaded at once (the move's write may not have committed yet):
	// the saved page, with the changes still waiting on top.
	alice.Goto("/example")
	alice.Wait("saved page with changes", func() bool { return order(alice) == "four,uno,two" && done(alice, "two") })
	if order(bob) != "one,two,three" {
		t.Fatalf("bob saw offline changes early: %s", order(bob))
	}

	alice.Online()
	alice.Wait("live again", func() bool { return state(alice) == "live" })
	alice.Wait("all confirmed", func() bool { return pendingCount(alice) == 0 })
	bob.Wait("bob sees them", func() bool { return order(bob) == "four,uno,two" && done(bob, "two") })
	for _, p := range []*e2e.Page{alice, bob} {
		p.Goto("/example")
		if order(p) != "four,uno,two" || !done(p, "two") {
			t.Fatalf("after reload: %s", order(p))
		}
	}
}

// Concurrent edits converge per field, last writer wins, by when each change was
// made, not when it arrived: an edit made offline before someone else's loses to
// it, one made after wins, and edits to different fields both stay.
func TestConcurrentOfflineEditsConverge(t *testing.T) {
	e2e.NeedsOfflineExample(t)
	app := e2e.Start(t)
	alice := app.Member(t, "alice@example.com", "Acme")
	bob := app.Join(t, alice, "bob@example.com")
	ids := addNotes(t, alice, "a", "b", "c")
	a, b, c := ids[0], ids[1], ids[2]
	ready(alice)
	bob.Goto("/example").Live()

	rename(bob, c, "c by bob") // before Alice's offline edit
	alice.Wait("alice sees bob's c", func() bool { return title(alice, c) == "c by bob" })

	alice.Offline()
	alice.Wait("shows offline", func() bool { return state(alice) == "offline" })
	rename(alice, a, "a by alice")
	alice.Click(`#notes > li[data-title="b"] button[aria-label="Done"]`)
	rename(alice, c, "c by alice")
	alice.Wait("queued", func() bool { return pendingCount(alice) == 3 })

	rename(bob, a, "a by bob") // after Alice's: wins
	rename(bob, b, "b by bob") // another field of the note Alice marked done
	bob.Wait("bob's edits saved", func() bool { return !done(bob, "b by bob") && title(bob, b) == "b by bob" })

	alice.Online()
	alice.Wait("all confirmed", func() bool { return pendingCount(alice) == 0 })
	want := func(p *e2e.Page) bool {
		return title(p, a) == "a by bob" && title(p, b) == "b by bob" && done(p, "b by bob") && title(p, c) == "c by alice"
	}
	for _, p := range []*e2e.Page{alice, bob} {
		p.Wait("converged", func() bool { return want(p) })
		p.Goto("/example")
		if !want(p) {
			t.Fatalf("after reload: a=%q b=%q c=%q", title(p, a), title(p, b), title(p, c))
		}
	}
}

// A queued change the server refuses (its note was deleted meanwhile) is undone,
// with a toast saying why.
func TestRefusedOfflineChangeIsUndone(t *testing.T) {
	e2e.NeedsOfflineExample(t)
	app := e2e.Start(t)
	alice := app.Member(t, "alice@example.com", "Acme")
	bob := app.Join(t, alice, "bob@example.com")
	ids := addNotes(t, alice, "keep", "doomed")
	ready(alice)

	alice.Offline()
	rename(alice, ids[1], "renamed")
	alice.Wait("queued", func() bool { return pendingCount(alice) == 1 })
	bob.HTTP.MustDo(t, "notes.delete.v1", map[string]any{"note_id": ids[1]})

	alice.Allow("the server responded with a status of 404")
	alice.Online()
	alice.Wait("refused and undone", func() bool {
		return pendingCount(alice) == 0 && order(alice) == "keep" && alice.Count("#toasts .toast[data-kind=error]") == 1
	})
}

// Changes queued in a tab that's then closed are sent from the next page opened,
// not lost.
func TestQueuedChangesOutliveTheTab(t *testing.T) {
	e2e.NeedsOfflineExample(t)
	app := e2e.Start(t)
	alice := app.Member(t, "alice@example.com", "Acme")
	ready(alice)
	alice.Offline()
	alice.MustElement("#new-note").MustInput("written offline").MustType(input.Enter)
	alice.Wait("queued", func() bool { return pendingCount(alice) == 1 })

	tab := alice.NewTab()
	alice.MustClose()
	alice.Online()
	tab.Goto("/").Wait("sent", func() bool {
		_, body := tab.HTTP.Page(t, "/example")
		return strings.Contains(body, "written offline")
	})
	ready(tab)
	if order(tab) != "written offline" || pendingCount(tab) != 0 {
		t.Fatalf("order = %s, pending = %d", order(tab), pendingCount(tab))
	}
}
