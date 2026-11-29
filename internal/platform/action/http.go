package action

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/httpx"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
	"github.com/aaronl1011/bootstrap-template/internal/platform/identity"
)

// Path is the route prefix for action ingress: POST /a/{name}.
const Path = "/a/"

// MaxBody bounds action payloads.
const MaxBody = 1 << 20

// Views renders action outcomes as HTML.
type Views struct {
	// Error renders a fragment for htmx callers (an error toast).
	Error func(e *catalog.Error) templ.Component
	// Success renders a fragment for htmx callers of actions declared with
	// catalog.Success (a toast).
	Success func(msg string) templ.Component
	// ErrorPage renders a full page for plain form posts (no JavaScript).
	ErrorPage func(e *catalog.Error, back string) templ.Component
	// SignIn, if set, returns where a signed-out visitor posting a plain form is sent
	// ("" for nowhere).
	SignIn func(r *http.Request, back string) string
}

// Handler serves POST /a/{name}. It's content-negotiated:
//
//	htmx (HX-Request)   → 200 with an empty body (or a success toast), or an error toast with 4xx
//	JSON (Accept/body)  → {"action_id","seq","duplicate"} or {"error":{…}}
//	plain HTML form     → 303 to _next / Referer (with a flash message), or an error page
//
// The Idempotency-Key header (or a _key form field) carries the action ID. A repeat
// returns the original result without re-running the action.
func Handler(d *Dispatcher, v Views, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := negotiate(r)
		name := r.PathValue("name")
		def, ok := d.cat.LookupAction(name)
		if !ok || def.Internal {
			respondErr(w, r, kind, v, catalog.NotFound("unknown action "+name))
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, MaxBody)
		payload, key, next, err := readPayload(r, def)
		if err != nil {
			respondErr(w, r, kind, v, err)
			return
		}
		who, _ := identity.From(r.Context()) // a visitor is the zero principal; Authorize decides

		res, err := d.Dispatch(r.Context(), Request{Name: name, ID: key, Payload: payload, Who: who})
		if err != nil {
			if e := catalog.AsError(err); e.Code == catalog.CodeInternal {
				log.ErrorContext(r.Context(), "action failed", "action", name, "err", err)
			}
			respondErr(w, r, kind, v, err)
			return
		}

		// Read-your-writes: don't answer until this node's projections include the
		// change, so a redirect or follow-up read sees it.
		if res.Seq > 0 {
			wctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			if err := d.proj.WaitFor(wctx, res.Seq); err != nil {
				log.WarnContext(r.Context(), "projection lagging", "action", name, "seq", res.Seq)
			}
			cancel()
		}

		w.Header().Set("Cache-Control", "no-store")
		switch {
		case kind == kindHTMX && def.Success != "" && v.Success != nil:
			httpx.Render(w, r, http.StatusOK, v.Success(def.Success))
		case kind == kindHTMX:
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusOK)
		case kind == kindJSON:
			writeJSON(w, http.StatusOK, map[string]any{"action_id": res.ActionID, "seq": res.Seq, "duplicate": res.Duplicate})
		default:
			if def.Success != "" {
				httpx.SetFlash(w, httpx.Flash{Kind: "success", Text: def.Success})
			}
			http.Redirect(w, r, next, http.StatusSeeOther)
		}
	})
}

type respKind int

const (
	kindForm respKind = iota
	kindHTMX
	kindJSON
)

func negotiate(r *http.Request) respKind {
	if httpx.IsHTMX(r) {
		return kindHTMX
	}
	if strings.Contains(r.Header.Get("Accept"), "application/json") || isJSON(r) {
		return kindJSON
	}
	return kindForm
}

func isJSON(r *http.Request) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mt == "application/json"
}

func readPayload(r *http.Request, def *catalog.ActionDef) (payload []byte, key id.ID, next string, err error) {
	keyStr := r.Header.Get("Idempotency-Key")
	if isJSON(r) {
		payload, err = io.ReadAll(r.Body)
		if err != nil {
			return nil, id.Nil, "", tooLarge(err)
		}
	} else {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			err = r.ParseMultipartForm(MaxBody)
		} else {
			err = r.ParseForm()
		}
		if err != nil {
			return nil, id.Nil, "", tooLarge(err)
		}
		if keyStr == "" {
			keyStr = r.PostForm.Get("_key")
		}
		next = r.PostForm.Get("_next")
		if payload, err = FormToJSON(def.Type, r.PostForm); err != nil {
			return nil, id.Nil, "", err
		}
	}
	if keyStr != "" {
		if key, err = id.Parse(keyStr); err != nil {
			return nil, id.Nil, "", catalog.Invalid("", "Idempotency-Key must be a UUID")
		}
	}
	return payload, key, safeNext(r, next), nil
}

func tooLarge(err error) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return catalog.Invalid("", "payload too large (max "+strconv.Itoa(MaxBody)+" bytes)")
	}
	return catalog.Invalid("", "unreadable body")
}

// safeNext only allows local paths, so _next can't be used as an open redirect.
func safeNext(r *http.Request, next string) string {
	if s := httpx.SafeNext(next, ""); s != "" {
		return s
	}
	if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host {
		return httpx.SafeNext(ref.RequestURI(), "/")
	}
	return "/"
}

func respondErr(w http.ResponseWriter, r *http.Request, kind respKind, v Views, err error) {
	e := catalog.AsError(err)
	w.Header().Set("Cache-Control", "no-store")
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	switch {
	case kind == kindJSON:
		writeJSON(w, e.Status(), map[string]any{"error": e})
	case kind == kindForm && e.Code == catalog.CodeUnauthorized && v.SignIn != nil && v.SignIn(r, safeNext(r, "")) != "":
		http.Redirect(w, r, v.SignIn(r, safeNext(r, "")), http.StatusSeeOther)
	case kind == kindHTMX && v.Error != nil:
		httpx.Render(w, r, e.Status(), v.Error(e))
	case v.ErrorPage != nil:
		httpx.Render(w, r, e.Status(), v.ErrorPage(e, safeNext(r, "")))
	default:
		http.Error(w, e.Message, e.Status())
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
