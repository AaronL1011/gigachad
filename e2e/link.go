//go:build e2e

package e2e

import (
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
)

// link is one browser profile's network connection to the app: an HTTP proxy the
// profile sends everything through (pages, its service worker, background sync),
// so a test can cut it (Offline) while other users stay connected. Browser
// offline emulation alone doesn't cover requests a service worker passes through.
type link struct {
	url string

	mu    sync.Mutex
	down  bool
	conns map[net.Conn]struct{}
}

func newLink(t *testing.T, target string) *link {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &link{url: "http://" + ln.Addr().String(), conns: map[net.Conn]struct{}{}}
	to, _ := url.Parse(target)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(to)
			r.Out.Host = r.In.Host // the app sees the address the browser used
		},
		FlushInterval: -1, // streams pass straight through
		ErrorLog:      nil,
		ErrorHandler:  func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	srv := &http.Server{
		Handler: proxy,
		ConnState: func(c net.Conn, s http.ConnState) {
			l.mu.Lock()
			defer l.mu.Unlock()
			switch s {
			case http.StateNew:
				if l.down {
					_ = c.Close()
					return
				}
				l.conns[c] = struct{}{}
			case http.StateClosed, http.StateHijacked:
				delete(l.conns, c)
			}
		},
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return l
}

// set cuts the link (dropping every open connection, streams included) or
// restores it.
func (l *link) set(up bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.down = !up
	if up {
		return
	}
	for c := range l.conns {
		_ = c.Close()
		delete(l.conns, c)
	}
}
