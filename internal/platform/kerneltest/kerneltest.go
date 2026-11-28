// Package kerneltest runs a real kernel (embedded NATS, SQLite, HTTP) in a temp dir
// for end-to-end module tests:
//
//	h := kerneltest.Start(t, example.Module())
//	res := h.Do(t, "notes.create.v1", map[string]any{"title": "hi"})
//	s := h.Stream(t, "", "example.notes")
//	msg := s.Next(t)
package kerneltest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aaronl1011/bootstrap-template/internal/platform/config"
	"github.com/aaronl1011/bootstrap-template/internal/platform/kernel"
)

// Harness is a running kernel.
type Harness struct {
	K   *kernel.Kernel
	URL string
	Dir string

	cancel context.CancelFunc
	done   chan error
}

// Start boots a kernel with mods in a fresh data directory and stops it at test end.
func Start(t testing.TB, mods ...kernel.Module) *Harness {
	t.Helper()
	return StartIn(t, t.TempDir(), mods...)
}

// StartIn boots a kernel over an existing data directory (to test restarts).
func StartIn(t testing.TB, dir string, mods ...kernel.Module) *Harness {
	t.Helper()
	cfg, err := config.LoadFrom(func(k string) string {
		switch k {
		case "APP_ENV":
			return "test"
		case "APP_DATA_DIR":
			return dir
		case "APP_LOG_LEVEL":
			return "error"
		case "APP_NODE":
			return "test"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	k, err := kernel.New(cfg, mods...)
	if err != nil {
		t.Fatal(err)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &Harness{K: k, URL: "http://" + ln.Addr().String(), Dir: dir, cancel: cancel, done: make(chan error, 1)}
	go func() { h.done <- k.ServeListener(ctx, ln) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := h.get(t, "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("kernel not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() { h.Stop(t) })
	return h
}

// Stop shuts the kernel down (idempotent).
func (h *Harness) Stop(t testing.TB) {
	if h.cancel == nil {
		return
	}
	h.cancel()
	h.cancel = nil
	select {
	case err := <-h.done:
		if err != nil {
			t.Errorf("serve: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Error("kernel did not stop")
	}
}

func (h *Harness) get(t testing.TB, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, h.URL+path, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

// Result is a JSON action response.
type Result struct {
	Status    int
	ActionID  string          `json:"action_id"`
	Seq       uint64          `json:"seq"`
	Duplicate bool            `json:"duplicate"`
	Error     json.RawMessage `json:"error"`
}

// Do posts a JSON action. key may be "" for a fresh one.
func (h *Harness) Do(t testing.TB, name string, payload any, key ...string) Result {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, h.URL+"/a/"+name, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if len(key) > 0 && key[0] != "" {
		req.Header.Set("Idempotency-Key", key[0])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var r Result
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		t.Fatal(err)
	}
	r.Status = resp.StatusCode
	return r
}

// MustDo is Do that fails the test on a non-200.
func (h *Harness) MustDo(t testing.TB, name string, payload any) Result {
	t.Helper()
	r := h.Do(t, name, payload)
	if r.Status != http.StatusOK {
		t.Fatalf("%s: %d %s", name, r.Status, r.Error)
	}
	return r
}

// Form posts form values the way a browser without JavaScript does (no redirects followed).
func (h *Harness) Form(t testing.TB, name string, form url.Values, headers ...string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, h.URL+"/a/"+name, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// Page GETs a path and returns status and body.
func (h *Harness) Page(t testing.TB, path string) (int, string) {
	t.Helper()
	resp, err := h.get(t, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Msg is one SSE message.
type Msg struct {
	ID    string
	Event string
	Data  string
}

// Stream is an open SSE connection.
type Stream struct {
	msgs chan Msg
	resp *http.Response
}

// Stream connects to /stream. lastID sets Last-Event-ID; query adds parameters
// (e.g. "json=1&after=3").
func (h *Harness) Stream(t testing.TB, lastID, query string, channels ...string) *Stream {
	t.Helper()
	q := url.Values{"ch": channels}
	u := h.URL + "/stream?" + q.Encode()
	if query != "" {
		u += "&" + query
	}
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("stream: %d", resp.StatusCode)
	}
	s := &Stream{msgs: make(chan Msg, 1024), resp: resp}
	go s.read()
	t.Cleanup(func() { cancel(); _ = resp.Body.Close() })
	return s
}

func (s *Stream) read() {
	defer close(s.msgs)
	sc := bufio.NewScanner(s.resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	var m Msg
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if len(data) > 0 || m.Event != "" || m.ID != "" {
				m.Data = strings.Join(data, "\n")
				s.msgs <- m
			}
			m, data = Msg{}, nil
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			m.ID = value
		case "event":
			m.Event = value
		case "data":
			data = append(data, value)
		}
	}
}

// Next returns the next message that carries data (skipping the open event and
// id-only heartbeats).
func (s *Stream) Next(t testing.TB) Msg {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				t.Fatal("stream closed")
			}
			if m.Event == "stream.open" || m.Data == "" {
				continue
			}
			return m
		case <-timeout:
			t.Fatal("timed out waiting for a stream message")
		}
	}
}

// NextEvent returns the next named event other than stream.open.
func (s *Stream) NextEvent(t testing.TB) Msg {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				t.Fatal("stream closed")
			}
			if m.Event != "" && m.Event != "stream.open" {
				return m
			}
		case <-timeout:
			t.Fatal("timed out waiting for a stream event")
		}
	}
}

// Quiet asserts nothing (besides heartbeats) arrives for d.
func (s *Stream) Quiet(t testing.TB, d time.Duration) {
	t.Helper()
	timeout := time.After(d)
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				return
			}
			if m.Event == "stream.open" || m.Data == "" {
				continue
			}
			t.Fatalf("unexpected message: %+v", m)
		case <-timeout:
			return
		}
	}
}
