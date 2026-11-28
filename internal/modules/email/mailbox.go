package email

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
	appmail "github.com/aaronl1011/bootstrap-template/internal/platform/mail"
)

// Captured is one message in the dev mailbox.
type Captured struct {
	ID   string    `json:"id"`
	At   time.Time `json:"at"`
	To   string    `json:"to"`
	Subj string    `json:"subject"`
	Text string    `json:"text"`
	HTML string    `json:"html,omitempty"`
	Tag  string    `json:"tag,omitempty"`
}

// Mailbox is a Mailer that keeps the latest messages in memory, for development and
// tests. It's node-local by design: it exists only where nothing is really sent.
type Mailbox struct {
	mu   sync.Mutex
	max  int
	msgs []Captured // newest last
}

// NewMailbox keeps up to max messages.
func NewMailbox(max int) *Mailbox { return &Mailbox{max: max} }

// Send captures m.
func (b *Mailbox) Send(_ context.Context, m appmail.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.msgs = append(b.msgs, Captured{
		ID: id.New().String(), At: time.Now().UTC(), To: m.To, Subj: m.Subject, Text: m.Text, HTML: m.HTML, Tag: m.Tag,
	})
	if over := len(b.msgs) - b.max; over > 0 {
		b.msgs = slices.Delete(b.msgs, 0, over)
	}
	return nil
}

// Messages returns captured mail, newest first, optionally only for one recipient.
func (b *Mailbox) Messages(to string) []Captured {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Captured, 0, len(b.msgs))
	for i := len(b.msgs) - 1; i >= 0; i-- {
		if to == "" || strings.EqualFold(b.msgs[i].To, to) {
			out = append(out, b.msgs[i])
		}
	}
	return out
}

func (b *Mailbox) get(msgID string) (Captured, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range b.msgs {
		if m.ID == msgID {
			return m, true
		}
	}
	return Captured{}, false
}

// DevPath is where the mailbox is served.
const DevPath = "/_dev/mail"

func (b *Mailbox) mount(k *kernel.Kernel) {
	k.HandleFunc("GET "+DevPath, func(w http.ResponseWriter, r *http.Request) {
		msgs := b.Messages(r.URL.Query().Get("to"))
		if strings.Contains(r.Header.Get("Accept"), "application/json") || r.URL.Query().Get("format") == "json" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(msgs)
			return
		}
		httpx.Render(w, r, http.StatusOK, mailboxPage(msgs))
	})
	// The HTML body is shown in a sandboxed frame with its own, looser policy: email
	// HTML relies on inline styles.
	k.HandleFunc("GET "+DevPath+"/{id}/html", func(w http.ResponseWriter, r *http.Request) {
		m, ok := b.get(r.PathValue("id"))
		if !ok || m.HTML == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data: https:; sandbox allow-popups allow-popups-to-escape-sandbox allow-top-navigation-by-user-activation")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(m.HTML))
	})
}
