// Package config loads typed runtime configuration from the environment.
//
// Every setting is an explicit field with a default. There's no reflection and no
// config files: the environment is the interface (12-factor). `make dev` loads
// `.env` for convenience.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"
)

// Env is the deployment environment.
type Env string

const (
	Dev  Env = "dev"
	Prod Env = "prod"
	Test Env = "test"
)

// Config is the complete runtime configuration.
type Config struct {
	Env             Env
	Addr            string        // listen address, e.g. ":8080"
	PublicURL       *url.URL      // externally visible origin, e.g. https://app.example.com
	DataDir         string        // directory for SQLite, JetStream and blobs
	NATSURL         string        // external NATS cluster; empty = embedded server
	Node            string        // this node's name (logs, NATS client name)
	WebDir          string        // dev only: serve assets from disk instead of the embedded FS
	LogLevel        slog.Level    // debug | info | warn | error
	ShutdownTimeout time.Duration // graceful-shutdown budget

	getenv func(string) string
}

// Get returns a raw setting by name, or def. Modules use it for their own settings
// (for example APP_SMTP_URL), so batteries own their configuration.
func (c Config) Get(key, def string) string {
	if c.getenv != nil {
		if v := strings.TrimSpace(c.getenv(key)); v != "" {
			return v
		}
	}
	return def
}

// Dev reports whether this is a development build/run.
func (c Config) Dev() bool { return c.Env == Dev }

// Secure reports whether the public origin is HTTPS (enables HSTS, secure cookies).
func (c Config) Secure() bool { return c.PublicURL.Scheme == "https" }

// Load reads configuration from the process environment.
func Load() (Config, error) { return LoadFrom(os.Getenv) }

// LoadFrom reads configuration using getenv, which makes it trivially testable.
func LoadFrom(getenv func(string) string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	var errs []error
	c := Config{
		Env:     Env(get("APP_ENV", string(Prod))),
		Addr:    get("APP_ADDR", ":8080"),
		DataDir: get("APP_DATA_DIR", "./data"),
		WebDir:  get("APP_WEB_DIR", "web/dist"),
		NATSURL: get("APP_NATS_URL", ""),
		Node:    get("APP_NODE", hostname()),
		getenv:  getenv,
	}

	switch c.Env {
	case Dev, Prod, Test:
	default:
		errs = append(errs, fmt.Errorf("APP_ENV: want dev|prod|test, got %q", c.Env))
	}

	if err := c.LogLevel.UnmarshalText([]byte(get("APP_LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, fmt.Errorf("APP_LOG_LEVEL: %w", err))
	}

	d, err := time.ParseDuration(get("APP_SHUTDOWN_TIMEOUT", "10s"))
	if err != nil {
		errs = append(errs, fmt.Errorf("APP_SHUTDOWN_TIMEOUT: %w", err))
	}
	c.ShutdownTimeout = d

	u, err := url.Parse(get("APP_PUBLIC_URL", "http://localhost:8080"))
	switch {
	case err != nil:
		errs = append(errs, fmt.Errorf("APP_PUBLIC_URL: %w", err))
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "":
		errs = append(errs, fmt.Errorf("APP_PUBLIC_URL: want an absolute http(s) origin, got %q", u))
	}
	c.PublicURL = u

	return c, errors.Join(errs...)
}

func hostname() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "node"
}
