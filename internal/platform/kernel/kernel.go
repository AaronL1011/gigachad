// Package kernel is the composition root's runtime: it loads config, builds the
// shared services, lets modules register themselves, and runs the HTTP server with
// graceful shutdown.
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
	"runtime/debug"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/platform/assets"
	"github.com/aaronl1011/bootstrap-template/internal/platform/config"
	"github.com/aaronl1011/bootstrap-template/internal/platform/devreload"
	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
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

	mux      *http.ServeMux
	ready    atomic.Bool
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
func Main(mods ...Module) {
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

// New builds a kernel and registers modules without starting the server.
func New(cfg config.Config, mods ...Module) (*Kernel, error) {
	k := &Kernel{
		Config:   cfg,
		Log:      newLogger(cfg),
		BootID:   fmt.Sprintf("%x", time.Now().UnixNano()),
		mux:      http.NewServeMux(),
		draining: make(chan struct{}),
	}
	slog.SetDefault(k.Log)

	dist := web.Dist()
	if cfg.Dev() {
		dist = os.DirFS(cfg.WebDir)
	}
	a, err := assets.New(dist, cfg.Dev())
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
		if !k.ready.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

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
		ui.WithEnv(ui.Env{Assets: k.Assets, Dev: k.Config.Dev()}),
	)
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
		return err
	case <-ctx.Done():
	}

	k.ready.Store(false)
	close(k.draining)
	stopWorkers()
	k.Log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), k.Config.ShutdownTimeout)
	defer cancel()
	errs := []error{srv.Shutdown(sctx)}
	for i := len(k.onStop) - 1; i >= 0; i-- {
		errs = append(errs, k.onStop[i](sctx))
	}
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
