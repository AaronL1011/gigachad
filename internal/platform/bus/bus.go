// Package bus runs the messaging backbone. By default it's a NATS server with
// JetStream embedded in this process, reached over an in-memory connection with no TCP
// and no ports. Point APP_NATS_URL at a cluster and the same code runs distributed.
package bus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Options configures the bus.
type Options struct {
	URL      string // external NATS URL; empty = embedded
	StoreDir string // JetStream storage for the embedded server
	Name     string // server / client name
	Log      *slog.Logger
}

// Bus is a connected NATS client plus, when embedded, the server it owns.
type Bus struct {
	Conn *nats.Conn
	JS   jetstream.JetStream

	server *server.Server
}

// Start brings up the bus.
func Start(o Options) (*Bus, error) {
	b := &Bus{}
	connOpts := []nats.Option{nats.Name(o.Name), nats.MaxReconnects(-1)}

	url := o.URL
	if url == "" {
		srv, err := server.NewServer(&server.Options{
			ServerName: o.Name,
			JetStream:  true,
			StoreDir:   o.StoreDir,
			DontListen: true, // in-process only
			NoSigs:     true, // the kernel owns signals
			NoLog:      o.Log == nil,
		})
		if err != nil {
			return nil, fmt.Errorf("bus: %w", err)
		}
		if o.Log != nil {
			srv.SetLoggerV2(&logger{o.Log.With("component", "nats")}, false, false, false)
		}
		srv.Start()
		if !srv.ReadyForConnections(10 * time.Second) {
			srv.Shutdown()
			return nil, errors.New("bus: embedded server not ready")
		}
		b.server = srv
		url = srv.ClientURL()
		connOpts = append(connOpts, nats.InProcessServer(srv))
	}

	nc, err := nats.Connect(url, connOpts...)
	if err != nil {
		b.shutdownServer()
		return nil, fmt.Errorf("bus: connect: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		b.shutdownServer()
		return nil, fmt.Errorf("bus: jetstream: %w", err)
	}
	b.Conn, b.JS = nc, js
	return b, nil
}

// Embedded reports whether this process runs the NATS server.
func (b *Bus) Embedded() bool { return b.server != nil }

// Close drains the connection and stops an embedded server.
func (b *Bus) Close(ctx context.Context) error {
	var err error
	if b.Conn != nil {
		done := make(chan struct{})
		b.Conn.SetClosedHandler(func(*nats.Conn) { close(done) })
		if err = b.Conn.Drain(); err == nil {
			select {
			case <-done:
			case <-ctx.Done():
				b.Conn.Close()
			}
		}
	}
	b.shutdownServer()
	return err
}

func (b *Bus) shutdownServer() {
	if b.server != nil {
		b.server.Shutdown()
		b.server.WaitForShutdown()
	}
}

// logger adapts slog to the NATS server's logger interface.
type logger struct{ l *slog.Logger }

func (l *logger) Noticef(f string, v ...any) { l.l.Debug(fmt.Sprintf(f, v...)) }
func (l *logger) Warnf(f string, v ...any)   { l.l.Warn(fmt.Sprintf(f, v...)) }
func (l *logger) Fatalf(f string, v ...any)  { l.l.Error(fmt.Sprintf(f, v...)) }
func (l *logger) Errorf(f string, v ...any)  { l.l.Error(fmt.Sprintf(f, v...)) }
func (l *logger) Debugf(f string, v ...any)  { l.l.Debug(fmt.Sprintf(f, v...)) }
func (l *logger) Tracef(f string, v ...any)  {}
