package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/aaronl1011/bootstrap-template/internal/modules/agent/store"
	"github.com/aaronl1011/bootstrap-template/internal/platform/action"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/llm"
)

// connections is the Connections page.
type connections struct {
	Name    string
	Models  []llm.Endpoint
	Keys    []store.AgentKey
	Created *createdKey
	MCPURL  string
	Tools   int
}

type createdKey struct{ Name, Secret string }

func (b *battery) connections(w http.ResponseWriter, r *http.Request) {
	b.showConnections(w, r, nil)
}

func (b *battery) showConnections(w http.ResponseWriter, r *http.Request, created *createdKey) {
	who, _ := identity.From(r.Context())
	keys, err := b.q.ListKeys(r.Context(), store.ListKeysParams{Tenant: who.Tenant, Actor: who.Actor})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	c := connections{
		Name: b.o.Name, Models: b.k.Models.Endpoints(), Keys: keys, Created: created,
		MCPURL: b.k.Config.PublicURL.JoinPath(MCPPath).String(), Tools: len(b.tb.For(who, AccessWrite, false)),
	}
	if created != nil {
		w.Header().Set("Cache-Control", "no-store") // the secret is shown once
	}
	httpx.Render(w, r, http.StatusOK, connectionsPage(c))
}

// KeyPrefix starts every connection key, so scanners and people can tell one.
const KeyPrefix = "agk_"

// createKey makes a connection key and shows its secret, once. Only a hash is
// stored (in the event log too).
func (b *battery) createKey(w http.ResponseWriter, r *http.Request) {
	who, _ := identity.From(r.Context())
	if err := r.ParseForm(); err != nil {
		httpx.Error(w, r, catalog.Invalid("form", "unreadable form"))
		return
	}
	secret := KeyPrefix + rand.Text() // 128 random bits
	add := AddKey{
		KeyID: id.New(), Name: strings.TrimSpace(r.PostForm.Get("name")), Hash: hash(secret),
		Prefix: secret[:len(KeyPrefix)+6], Access: r.PostForm.Get("access"),
	}
	sys := identity.Principal{Actor: who.Actor, Tenant: who.Tenant, Role: identity.System}
	res, err := b.k.Actions.Dispatch(r.Context(), action.Request{Value: add, Who: sys})
	if err == nil {
		err = b.k.Projector.WaitFor(r.Context(), res.Seq)
	}
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	b.showConnections(w, r, &createdKey{Name: add.Name, Secret: secret})
}

func hash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// keyPrincipal resolves a request's Bearer key to whom it acts for, with their
// role now (so a removed member's keys stop working at once).
func (b *battery) keyPrincipal(r *http.Request) (identity.Principal, store.AgentKey, error) {
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !strings.HasPrefix(secret, KeyPrefix) {
		return identity.Principal{}, store.AgentKey{}, errNoKey
	}
	k, err := b.q.KeyByHash(r.Context(), hash(strings.TrimSpace(secret)))
	if errors.Is(err, sql.ErrNoRows) {
		return identity.Principal{}, k, errNoKey
	}
	if err != nil {
		return identity.Principal{}, k, err
	}
	who, err := b.r.principal(r.Context(), k.Tenant, k.Actor, "mcp:"+k.Name)
	if err == nil && who.Role == "" {
		err = errNoKey
	}
	return who, k, err
}

var errNoKey = errors.New("agent: no valid key")

// connectionThread is where a key's proposals wait: one thread per key.
func connectionThread(k store.AgentKey) id.ID {
	return id.Derive("agent.connection", k.Tenant+"/"+k.ID.String())
}

// propose files a connected agent's call for its person to decide.
func (b *battery) propose(ctx context.Context, who identity.Principal, k store.AgentKey, t *Tool, args json.RawMessage) error {
	p := Propose{
		ThreadID: connectionThread(k), Title: "From " + k.Name,
		Proposal: Proposed{CallID: "m" + id.New().String(), Tool: t.Name, Args: args, Via: who.Agent},
	}
	sys := identity.Principal{Actor: who.Actor, Tenant: who.Tenant, Role: identity.System, Agent: who.Agent}
	_, err := b.k.Actions.Dispatch(ctx, action.Request{Value: p, Who: sys})
	return err
}

// mcpExample is a client configuration for a new key (the common mcpServers shape).
func mcpExample(endpoint, secret string) string {
	b, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"app": map[string]any{
		"type": "http", "url": endpoint, "headers": map[string]string{"Authorization": "Bearer " + secret},
	}}}, "", "  ")
	return string(b)
}
