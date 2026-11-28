// Package kernel is the composition root's runtime: it loads config, builds the
// shared services, lets modules register themselves, and runs the HTTP server with
// graceful shutdown.
//
// Lifecycle: New constructs every service without I/O, so modules can register
// against them (and `app gen` can describe the catalog). Start does the I/O: it
// migrates SQLite, boots NATS, opens the event log and starts the projector and the
// stream hub. Serve runs HTTP and then tears down in reverse order.
//
// A module is a self-contained package with one entry point:
//
//	func Module() kernel.Module
//
// Removing a feature means deleting its line in cmd/app/main.go and its folder.
package kernel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/platform/action"
	"github.com/aaronl1011/bootstrap-template/internal/platform/assets"
	"github.com/aaronl1011/bootstrap-template/internal/platform/bus"
	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/codegen"
	"github.com/aaronl1011/bootstrap-template/internal/platform/config"
	"github.com/aaronl1011/bootstrap-template/internal/platform/db"
	"github.com/aaronl1011/bootstrap-template/internal/platform/devreload"
	"github.com/aaronl1011/bootstrap-template/internal/platform/eventlog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
	"github.com/aaronl1011/bootstrap-template/internal/platform/projection"
	"github.com/aaronl1011/bootstrap-template/internal/platform/stream"
	"github.com/aaronl1011/bootstrap-template/internal/ui"
	"github.com/aaronl1011/bootstrap-template/web"
)

// Module is a unit of functionality that registers routes, actions, events, jobs…
type Module interface {
	Name() string
	Register(k *Kernel) error
}

// ModuleFunc adapts a function into a Module.
type ModuleFunc struct {
	ID string
	Fn func(k *Kernel) error
}

func (m ModuleFunc) Name() string             { return m.ID }
func (m ModuleFunc) Register(k *Kernel) error { return m.Fn(k) }

// Kernel exposes the shared services modules build on.
type Kernel struct {
	Config config.Config
	Log    *slog.Logger
	Assets *assets.Assets
	BootID string // changes every process start; used by dev reload

	Catalog   *catalog.Catalog      // every action and event
	DB        *db.DB                // node-local projections
	Projector *projection.Projector // event log → DB
	Stream    *stream.Hub           // DB commits → browsers
	Actions   *action.Dispatcher    // the one way to change state

	// Identify resolves the acting principal of a request. Auth modules replace it.
	Identify identity.Resolver

	// Available after Start.
	Bus    *bus.Bus
	Events *eventlog.Log

	mux      *http.ServeMux
	ready    atomic.Bool
	started  bool
	stopCore context.CancelFunc
	onStop   []func(context.Context) error
	workers  []func(context.Context)
	modules  []string
	draining chan struct{}
}

// Draining is closed when graceful shutdown begins. Long-lived handlers (SSE streams)
// must return when it closes, so in-flight requests can finish while streams end.
func (k *Kernel) Draining() <-chan struct{} { return k.draining }

// Handle registers a route using net/http pattern syntax ("GET /tasks/{id}").
func (k *Kernel) Handle(pattern string, h http.Handler) { k.mux.Handle(pattern, h) }

// HandleFunc registers a route handler function.
func (k *Kernel) HandleFunc(pattern string, h http.HandlerFunc) { k.mux.Handle(pattern, h) }

// OnStop registers a shutdown hook. Hooks run in reverse registration order.
func (k *Kernel) OnStop(fn func(context.Context) error) { k.onStop = append(k.onStop, fn) }

// Go registers a background worker that runs for the lifetime of the server. Its
// context is cancelled when shutdown begins.
func (k *Kernel) Go(fn func(context.Context)) { k.workers = append(k.workers, fn) }

// Main runs the app and exits non-zero on failure. Use it from cmd/app.
//
//	app          serve (configured by APP_* environment variables)
//	app gen DIR  write generated client types and schemas under DIR (the repo root)
func Main(mods ...Module) {
	if len(os.Args) > 2 && os.Args[1] == "gen" {
		if err := Gen(os.Args[2], mods...); err != nil {
			fmt.Fprintln(os.Stderr, "gen:", err)
			os.Exit(1)
		}
		return
	}
	if err := Run(context.Background(), mods...); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

// Run loads configuration from the environment and serves until SIGINT/SIGTERM.
func Run(ctx context.Context, mods ...Module) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	k, err := New(cfg, mods...)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return k.Serve(ctx)
}

// Gen registers modules without starting anything and writes generated artifacts.
func Gen(root string, mods ...Module) error {
	cfg, _ := config.LoadFrom(func(string) string { return "" })
	cfg.Env = config.Test
	k, err := New(cfg, mods...)
	if err != nil {
		return err
	}
	return codegen.Write(k.Catalog, root)
}

// New builds a kernel and registers modules. It does no I/O.
func New(cfg config.Config, mods ...Module) (*Kernel, error) {
	k := &Kernel{
		Config:   cfg,
		Log:      newLogger(cfg),
		BootID:   fmt.Sprintf("%x", time.Now().UnixNano()),
		Identify: identity.Anonymous,
		mux:      http.NewServeMux(),
		draining: make(chan struct{}),
	}
	slog.SetDefault(k.Log)

	database, err := db.Open(filepath.Join(cfg.DataDir, "app.db"))
	if err != nil {
		return nil, err
	}
	k.DB = database
	k.DB.Migrations("platform", projection.Migrations())
	k.Catalog = catalog.New()
	k.Projector = projection.New(k.Catalog, k.DB, k.Log)
	k.Stream = stream.New(k.Catalog, k.Projector, k.Log)
	k.Actions = action.New(k.Catalog, k.DB, k.Projector, k.Log)

	var a *assets.Assets
	dist := web.Dist()
	if cfg.Dev() {
		dist = os.DirFS(cfg.WebDir)
	}
	a, err = assets.New(dist, cfg.Dev())
	if err != nil {
		return nil, err
	}
	k.Assets = a
	k.mux.Handle("GET "+assets.Prefix, a)
	for _, p := range a.RootFiles() {
		k.mux.Handle("GET "+p, a)
	}

	if cfg.Dev() {
		r := devreload.New(cfg.WebDir, k.BootID, a, k.Log, k.draining)
		k.Handle("GET "+devreload.Path, r)
		k.Go(r.Watch)
	}

	k.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	k.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !k.ready.Load() || !k.Projector.Ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	k.Stream.BaseContext = func() context.Context { return ui.ContextWithEnv(context.Background(), k.uiEnv()) }
	k.Handle("POST "+action.Path+"{name}", action.Handler(k.Actions, action.Views{
		Error: ui.ActionError, ErrorPage: ui.ActionErrorPage,
	}, k.Log))
	k.Handle("GET "+stream.Path, k.Stream.Handler(k.draining))

	for _, m := range mods {
		if err := m.Register(k); err != nil {
			return nil, fmt.Errorf("module %s: %w", m.Name(), err)
		}
		k.modules = append(k.modules, m.Name())
	}
	return k, nil
}

// Handler returns the fully wrapped root handler.
func (k *Kernel) Handler() http.Handler {
	return httpx.Chain(k.mux,
		httpx.WithRecover(k.Log),
		httpx.WithRequestID(),
		httpx.WithLogging(k.Log),
		httpx.WithSecurityHeaders(httpx.SecurityOptions{HSTS: k.Config.Secure()}),
		httpx.WithCrossOriginProtection(),
		httpx.WithCompression(),
		withSpeculationRules(k.Assets),
		ui.WithEnv(k.uiEnv()),
		k.withIdentity(),
	)
}

func (k *Kernel) uiEnv() ui.Env { return ui.Env{Assets: k.Assets, Dev: k.Config.Dev()} }

// withIdentity attaches the request's principal. Failure leaves it unset, and
// handlers that need it answer 401.
func (k *Kernel) withIdentity() httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, err := k.Identify(r); err == nil {
				r = r.WithContext(identity.With(r.Context(), p))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Start performs startup I/O: storage, bus, event log, projector and stream hub.
// It's idempotent, and Serve calls it. Tests call it directly to use the kernel
// without a listener, then call Stop.
func (k *Kernel) Start(ctx context.Context) error {
	if k.started {
		return nil
	}
	if err := os.MkdirAll(k.Config.DataDir, 0o750); err != nil {
		return fmt.Errorf("data dir: %w", err)
	}
	if err := k.DB.Migrate(ctx); err != nil {
		return err
	}
	b, err := bus.Start(bus.Options{
		URL: k.Config.NATSURL, StoreDir: filepath.Join(k.Config.DataDir, "nats"), Name: k.Config.Node, Log: k.Log,
	})
	if err != nil {
		return err
	}
	k.Bus = b
	el, err := eventlog.Open(ctx, b.Conn, b.JS)
	if err != nil {
		return errors.Join(err, b.Close(ctx))
	}
	k.Events = el
	k.Actions.Attach(el)

	core, stop := context.WithCancel(context.Background())
	k.stopCore = stop
	if err := k.Stream.Start(core, el); err != nil {
		stop()
		return errors.Join(err, b.Close(ctx))
	}
	if err := k.Projector.Start(core, el); err != nil {
		stop()
		return errors.Join(err, b.Close(ctx))
	}
	k.started = true
	return nil
}

// Stop releases what Start acquired, after the hooks registered with OnStop.
func (k *Kernel) Stop(ctx context.Context) error {
	var errs []error
	for i := len(k.onStop) - 1; i >= 0; i-- {
		errs = append(errs, k.onStop[i](ctx))
	}
	k.onStop = nil
	if k.started {
		k.stopCore()
		errs = append(errs, k.Bus.Close(ctx))
		k.started = false
	}
	errs = append(errs, k.DB.Close())
	return errors.Join(errs...)
}

// Serve listens on Config.Addr until ctx is cancelled, then shuts down gracefully.
func (k *Kernel) Serve(ctx context.Context) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", k.Config.Addr)
	if err != nil {
		return err
	}
	return k.ServeListener(ctx, ln)
}

// ServeListener is Serve on an existing listener (used by tests and tools).
func (k *Kernel) ServeListener(ctx context.Context, ln net.Listener) error {
	if err := k.Start(ctx); err != nil {
		_ = ln.Close()
		return errors.Join(err, k.DB.Close())
	}
	srv := &http.Server{
		Handler:           k.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No global WriteTimeout: SSE streams are long-lived. Handlers that need one
		// set it with http.ResponseController.
		ErrorLog: slog.NewLogLogger(k.Log.Handler(), slog.LevelWarn),
	}

	wctx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()
	for _, fn := range k.workers {
		go fn(wctx)
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	k.ready.Store(true)
	k.Log.Info("listening", "addr", ln.Addr().String(), "env", k.Config.Env, "modules", k.modules, "rev", revision())

	select {
	case err := <-errc:
		return errors.Join(err, k.Stop(context.Background()))
	case <-ctx.Done():
	}

	k.ready.Store(false)
	close(k.draining)
	stopWorkers()
	k.Log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), k.Config.ShutdownTimeout)
	defer cancel()
	errs := []error{srv.Shutdown(sctx), k.Stop(sctx)}
	if err := errors.Join(errs...); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// withSpeculationRules advertises prefetch rules on document navigations through the
// Speculation-Rules header. It's CSP-clean, with no inline <script type=speculationrules>.
func withSpeculationRules(a *assets.Assets) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Sec-Fetch-Dest") == "document" && a.Has("speculation.json") {
				w.Header().Set("Speculation-Rules", `"`+a.URL("speculation.json")+`"`)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.Dev() {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}

func revision() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return s.Value[:7]
			}
		}
	}
	return "dev"
}
