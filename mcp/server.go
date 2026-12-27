// Package mcp exposes go-text-lint as a Model Context Protocol server.
//
// It implements the JSON-RPC 2.0 core of MCP (initialize, ping, tools,
// resources) and two transports: Streamable HTTP (stateless, JSON responses,
// mounted at /mcp) and stdio (newline-delimited JSON) for desktop clients.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/sh-sunfaded/go-text-lint/internal/service"
)

// SupportedProtocolVersions lists the MCP revisions this server speaks,
// newest first.
var SupportedProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC error codes.
const (
	codeParseError       = -32700
	codeInvalidRequest   = -32600
	codeMethodNotFound   = -32601
	codeInvalidParams    = -32602
	codeInternalError    = -32603
	codeResourceNotFound = -32002
)

const maxMessageBytes = 4 << 20

// Options configures the server.
type Options struct {
	// Token, when set, is required as "Authorization: Bearer <token>" on
	// HTTP requests.
	Token string
	// AllowedOrigins lists browser origins accepted in addition to
	// localhost ones (DNS rebinding protection). "*" accepts any origin.
	AllowedOrigins []string
	// ReadOnly hides the add_dict_term tool.
	ReadOnly bool
	Logger   *slog.Logger
}

// Server is an MCP server backed by a service.
type Server struct {
	svc  *service.Service
	opts Options
	log  *slog.Logger
}

// NewServer returns a server for svc.
func NewServer(svc *service.Service, opts Options) *Server {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Server{svc: svc, opts: opts, log: log}
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func errResponse(id json.RawMessage, code int, msg string) *response {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

// HandleMessage processes one JSON-RPC message (or batch) and returns the
// encoded reply, or nil when nothing is to be sent back (notifications and
// responses).
func (s *Server) HandleMessage(ctx context.Context, raw []byte) []byte {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return mustJSON(errResponse(nil, codeInvalidRequest, "empty message"))
	}
	if raw[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(raw, &batch); err != nil {
			return mustJSON(errResponse(nil, codeParseError, "parse error: "+err.Error()))
		}
		if len(batch) == 0 {
			return mustJSON(errResponse(nil, codeInvalidRequest, "empty batch"))
		}
		var replies []*response
		for _, m := range batch {
			if r := s.handleOne(ctx, m); r != nil {
				replies = append(replies, r)
			}
		}
		if len(replies) == 0 {
			return nil
		}
		return mustJSON(replies)
	}
	if r := s.handleOne(ctx, raw); r != nil {
		return mustJSON(r)
	}
	return nil
}

func (s *Server) handleOne(ctx context.Context, raw json.RawMessage) *response {
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		return errResponse(nil, codeParseError, "parse error: "+err.Error())
	}
	if req.Method == "" {
		// A response from the client (we never send requests) or garbage.
		var probe map[string]json.RawMessage
		_ = json.Unmarshal(raw, &probe)
		if _, ok := probe["result"]; ok {
			return nil
		}
		if _, ok := probe["error"]; ok {
			return nil
		}
		return errResponse(req.ID, codeInvalidRequest, "missing method")
	}
	if req.JSONRPC != "2.0" {
		return errResponse(req.ID, codeInvalidRequest, `jsonrpc must be "2.0"`)
	}
	isNotification := len(req.ID) == 0

	result, rerr := s.dispatch(ctx, req)
	if isNotification {
		return nil
	}
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &response{JSONRPC: "2.0", ID: req.ID, Result: result}
}

func (s *Server) dispatch(ctx context.Context, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return s.initialize(req.Params)
	case "ping":
		return struct{}{}, nil
	case "notifications/initialized", "notifications/cancelled", "notifications/roots/list_changed":
		return nil, nil
	case "tools/list":
		return map[string]any{"tools": s.tools()}, nil
	case "tools/call":
		return s.callTool(ctx, req.Params)
	case "resources/list":
		return map[string]any{"resources": resourceList()}, nil
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "resources/read":
		return s.readResource(req.Params)
	}
	if strings.HasPrefix(req.Method, "notifications/") {
		return nil, nil
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "method not found: " + req.Method}
}

const instructions = `go-text-lint は日本語テキストの文言破損（簡体字・繁体字・ハングル・キリル文字の混入、全角英数、不可視文字、和文中のラテン文字）を検出し、修正案を返します。
生成した日本語の文章を確定する前に inspect_text で検査し、action が "replace" / "delete" の項目は corrected の内容を採用、"review" の項目は文脈を見て判断してください。
go-text-lint checks Japanese text for corrupted characters and returns fixes.`

func (s *Server) initialize(params json.RawMessage) (any, *rpcError) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "invalid initialize params: " + err.Error()}
		}
	}
	version := SupportedProtocolVersions[0]
	for _, v := range SupportedProtocolVersions {
		if v == p.ProtocolVersion {
			version = v
		}
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools":     map[string]any{"listChanged": false},
			"resources": map[string]any{"listChanged": false, "subscribe": false},
		},
		"serverInfo": map[string]any{
			"name":    "go-text-lint",
			"title":   "go-text-lint (Japanese text corruption checker)",
			"version": s.svc.Version,
		},
		"instructions": instructions,
	}, nil
}

// Handler returns the Streamable HTTP transport. It answers POST with JSON
// (no SSE streams and no sessions are needed: every call is independent).
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.originAllowed(r) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if s.opts.Token != "" && !bearerMatches(r, s.opts.Token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="go-text-lint"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "this server only accepts POST (no SSE stream)", http.StatusMethodNotAllowed)
			return
		}
		if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supported(v) {
			http.Error(w, "unsupported MCP-Protocol-Version: "+v, http.StatusBadRequest)
			return
		}

		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMessageBytes))
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, errResponse(nil, codeInvalidRequest, "message too large"))
			return
		}
		reply := s.HandleMessage(r.Context(), body)
		if reply == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		status := http.StatusOK
		var probe response
		if json.Unmarshal(reply, &probe) == nil && probe.Error != nil && probe.Error.Code == codeParseError {
			status = http.StatusBadRequest
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(reply)
	})
}

// ServeStdio reads newline-delimited JSON-RPC messages from in and writes
// replies to out until in ends or ctx is cancelled.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), maxMessageBytes)
	bw := bufio.NewWriter(out)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		reply := s.HandleMessage(ctx, line)
		if reply == nil {
			continue
		}
		if _, err := bw.Write(append(reply, '\n')); err != nil {
			return err
		}
		if err := bw.Flush(); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func (s *Server) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // not a browser
	}
	for _, o := range s.opts.AllowedOrigins {
		if o == "*" || strings.EqualFold(o, origin) {
			return true
		}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func bearerMatches(r *http.Request, token string) bool {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(h[len(prefix):])), []byte(token)) == 1
}

func supported(v string) bool {
	for _, s := range SupportedProtocolVersions {
		if s == v {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(errResponse(nil, codeInternalError, fmt.Sprintf("encode reply: %v", err)))
	}
	return b
}
