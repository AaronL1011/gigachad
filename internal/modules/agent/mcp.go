package agent

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/aaronl1011/bootstrap-template/internal/platform/catalog"
	"github.com/aaronl1011/bootstrap-template/internal/platform/id"
)

// The MCP endpoint (Model Context Protocol, Streamable HTTP transport): any MCP
// client can list this app's tools and call them as the key's owner. It answers
// each request with one JSON response; there are no server-initiated messages,
// so there's no session and GET is refused, as the transport allows.

// MCPVersions are the protocol revisions it speaks, newest first.
var MCPVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"` // absent on notifications
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// JSON-RPC error codes.
const (
	rpcParse         = -32700
	rpcNoMethod      = -32601
	rpcInvalidParams = -32602
)

type mcpTool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations map[string]bool `json:"annotations,omitempty"`
}

type mcpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpCallResult struct {
	Content           []mcpContent    `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError"`
}

func mcpNoStream(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", "POST")
	http.Error(w, "this MCP server answers POSTs only", http.StatusMethodNotAllowed)
}

func (b *battery) mcp(w http.ResponseWriter, r *http.Request) {
	// A browser page on another site mustn't reach a local server (DNS rebinding).
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Host != r.Host {
			http.Error(w, "cross-origin MCP requests are refused", http.StatusForbidden)
			return
		}
	}
	who, key, err := b.keyPrincipal(r)
	if err != nil {
		if !errors.Is(err, errNoKey) {
			b.k.Log.ErrorContext(r.Context(), "mcp key", "err", err)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp", error="invalid_token"`)
		http.Error(w, "a valid agent key is required: create one on the Connections page", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPC(w, rpcResponse{ID: json.RawMessage("null"), Error: &rpcError{rpcParse, "unreadable JSON-RPC message (batches aren't supported)"}})
		return
	}
	if req.ID == nil { // a notification (or a response): nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res := rpcResponse{ID: req.ID}
	tools := b.tb.For(who, key.Access, false)
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := MCPVersions[0]
		if slices.Contains(MCPVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		res.Result = map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": b.r.app, "version": "1"},
			"instructions": "These tools act in " + b.r.app + " as the person who made your key, with their permissions. " +
				"Tools marked as needing approval are proposed to them when you call them, and run only if they approve.",
		}
	case "ping":
		res.Result = map[string]any{}
	case "tools/list":
		list := make([]mcpTool, 0, len(tools))
		for _, t := range tools {
			mt := mcpTool{Name: t.Wire, Title: t.Doc, Description: t.Description(), InputSchema: t.Schema}
			if t.Query {
				mt.Annotations = map[string]bool{"readOnlyHint": true}
			}
			list = append(list, mt)
		}
		res.Result = map[string]any{"tools": list}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			res.Error = &rpcError{rpcInvalidParams, "want {name, arguments}"}
			break
		}
		i := slices.IndexFunc(tools, func(t *Tool) bool { return t.Wire == p.Name })
		if i < 0 {
			res.Error = &rpcError{rpcInvalidParams, "unknown tool " + p.Name}
			break
		}
		t := tools[i]
		var ran ToolRan
		if t.Autonomy == catalog.Confirm {
			if err := b.propose(r.Context(), who, key, t, args(p.Arguments)); err != nil {
				ran = failed(r.Context(), b.k.Log, t, err)
			} else {
				ran = ok(map[string]any{"ok": true, "proposed": true,
					"message": "Proposed for approval. It runs only if they approve it, which they do in the app."}, 0)
			}
		} else {
			ran = b.tb.Run(r.Context(), who, t, id.New(), args(p.Arguments))
		}
		res.Result = mcpCallResult{Content: []mcpContent{{Type: "text", Text: string(ran.Result)}}, StructuredContent: ran.Result, IsError: !ran.OK}
	default:
		res.Error = &rpcError{rpcNoMethod, "unsupported method " + req.Method}
	}
	writeRPC(w, res)
}

func args(a json.RawMessage) json.RawMessage {
	if len(a) == 0 || string(a) == "null" {
		return json.RawMessage("{}")
	}
	return a
}

func writeRPC(w http.ResponseWriter, res rpcResponse) {
	res.JSONRPC = "2.0"
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}
