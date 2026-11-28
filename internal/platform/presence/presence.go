// Package presence answers "who is here right now" across nodes. A principal is
// present in a tenant while they have a live stream open on any node. Each node
// heartbeats its own streams into a NATS KV bucket whose entries expire, so a node
// that dies takes its users offline within one TTL, with nothing to clean up.
package presence

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
)

// Bucket is the KV bucket holding presence.
const Bucket = "presence"

// Every is the heartbeat interval; entries live for TTL, so a user goes offline
// between TTL-Every and TTL after their last stream closes.
var (
	Every = 20 * time.Second
	TTL   = 60 * time.Second
)

// Tracker heartbeats local streams and answers presence queries.
type Tracker struct {
	kv   jetstream.KeyValue
	log  *slog.Logger
	node string
}

// Start opens the bucket and heartbeats who() until ctx ends. who lists the
// principals with streams open on this node.
func Start(ctx context.Context, js jetstream.JetStream, node string, log *slog.Logger, who func() []identity.Principal) (*Tracker, error) {
	kv, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{
		Bucket: Bucket, Description: "who has a live stream open", History: 1, TTL: TTL,
		Storage: jetstream.MemoryStorage,
	})
	if err != nil {
		return nil, fmt.Errorf("presence: %w", err)
	}
	t := &Tracker{kv: kv, log: log, node: sanitize(node)}
	go func() {
		tick := time.NewTicker(Every)
		defer tick.Stop()
		for {
			t.beat(ctx, who())
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return t, nil
}

func (t *Tracker) beat(ctx context.Context, ps []identity.Principal) {
	for _, p := range ps {
		if !p.InTenant() || p.Role == identity.System {
			continue
		}
		// One key per node, so two nodes serving one user don't fight over it.
		if _, err := t.kv.Put(ctx, key(p.Tenant, p.Actor, t.node), nil); err != nil && ctx.Err() == nil {
			t.log.Warn("presence heartbeat", "err", err)
			return
		}
	}
}

// Touch marks p present now, without waiting for the next heartbeat. Call it when a
// stream opens.
func (t *Tracker) Touch(ctx context.Context, p identity.Principal) {
	if t != nil {
		t.beat(ctx, []identity.Principal{p})
	}
}

// Online returns the actors present in tenant.
func (t *Tracker) Online(ctx context.Context, tenant string) (map[string]bool, error) {
	out := map[string]bool{}
	if t == nil {
		return out, nil
	}
	lister, err := t.kv.ListKeysFiltered(ctx, sanitize(tenant)+".>")
	if errors.Is(err, jetstream.ErrNoKeysFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for k := range lister.Keys() {
		parts := strings.Split(k, ".")
		if len(parts) == 3 {
			out[unsanitize(parts[1])] = true
		}
	}
	return out, nil
}

func key(tenant, actor, node string) string {
	return sanitize(tenant) + "." + sanitize(actor) + "." + node
}

// sanitize makes s one KV key token: actors may hold any characters.
func sanitize(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "=%02x", c)
		}
	}
	return b.String()
}

func unsanitize(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '=' && i+3 <= len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
