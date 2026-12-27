package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh-sunfaded/go-text-lint/internal/service"
	"github.com/sh-sunfaded/go-text-lint/lint"
)

func newTestServer(t *testing.T, opts Options) (*Server, *service.Service) {
	t.Helper()
	table, err := lint.LoadDefaultTables()
	if err != nil {
		t.Fatal(err)
	}
	svc := &service.Service{Linter: lint.New(table), AIName: "none", Version: "test", FileRoot: t.TempDir()}
	return NewServer(svc, opts), svc
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  map[string]any  `json:"result"`
	Error   *rpcError       `json:"error"`
}

func call(t *testing.T, s *Server, msg string) rpcReply {
	t.Helper()
	raw := s.HandleMessage(context.Background(), []byte(msg))
	if raw == nil {
		t.Fatalf("no reply to %s", msg)
	}
	var r rpcReply
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("reply %q: %v", raw, err)
	}
	return r
}

func TestInitializeNegotiation(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	for client, want := range map[string]string{
		"2025-06-18": "2025-06-18",
		"2024-11-05": "2024-11-05",
		"1999-01-01": SupportedProtocolVersions[0],
	} {
		r := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+client+`","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
		if r.Error != nil || r.Result["protocolVersion"] != want {
			t.Errorf("client %s: %+v", client, r)
		}
		caps := r.Result["capabilities"].(map[string]any)
		if _, ok := caps["tools"]; !ok {
			t.Errorf("no tools capability: %v", caps)
		}
		if r.Result["serverInfo"].(map[string]any)["name"] != "go-text-lint" {
			t.Errorf("serverInfo = %v", r.Result["serverInfo"])
		}
	}
}

func TestToolsList(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	r := call(t, s, `{"jsonrpc":"2.0","id":"a","method":"tools/list"}`)
	if string(r.ID) != `"a"` {
		t.Errorf("id = %s", r.ID)
	}
	names := map[string]bool{}
	for _, tl := range r.Result["tools"].([]any) {
		m := tl.(map[string]any)
		names[m["name"].(string)] = true
		if m["inputSchema"].(map[string]any)["type"] != "object" {
			t.Errorf("%v: inputSchema type", m["name"])
		}
	}
	for _, n := range []string{"inspect_text", "inspect_file", "add_dict_term", "get_dict"} {
		if !names[n] {
			t.Errorf("missing tool %s", n)
		}
	}

	ro, _ := newTestServer(t, Options{ReadOnly: true})
	r = call(t, ro, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, tl := range r.Result["tools"].([]any) {
		if tl.(map[string]any)["name"] == "add_dict_term" {
			t.Error("read-only server lists add_dict_term")
		}
	}
}

func TestToolCalls(t *testing.T) {
	s, svc := newTestServer(t, Options{})
	if err := os.WriteFile(filepath.Join(svc.FileRoot, "f.txt"), []byte("ゼロ\u200B幅"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inspect_text","arguments":{"text":"この文字は选です"}}}`)
	if r.Result["isError"] != false {
		t.Fatalf("inspect_text: %+v", r)
	}
	sc := r.Result["structuredContent"].(map[string]any)
	if sc["corrected"] != "この文字は選です" {
		t.Errorf("structuredContent = %v", sc)
	}
	text := r.Result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"corrected": "この文字は選です"`) {
		t.Errorf("text content = %s", text)
	}

	r = call(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"inspect_file","arguments":{"path":"f.txt"}}}`)
	if sc := r.Result["structuredContent"].(map[string]any); sc["corrected_content"] != "ゼロ幅" {
		t.Errorf("inspect_file: %+v", r.Result)
	}
	r = call(t, s, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"inspect_file","arguments":{"path":"../etc/passwd"}}}`)
	if r.Result["isError"] != true {
		t.Errorf("traversal not refused: %+v", r.Result)
	}

	r = call(t, s, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"add_dict_term","arguments":{"term":"ﾃｽﾄ","type":"full_width_alnum","correct":"テスト"}}}`)
	if r.Result["structuredContent"].(map[string]any)["success"] != true {
		t.Errorf("add_dict_term: %+v", r.Result)
	}
	r = call(t, s, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_dict","arguments":{}}}`)
	terms := r.Result["structuredContent"].(map[string]any)["terms"].([]any)
	found := false
	for _, e := range terms {
		if e.(map[string]any)["term"] == "ﾃｽﾄ" {
			found = true
		}
	}
	if !found {
		t.Error("get_dict lacks the added term")
	}

	// Tool-level errors are results with isError, not JSON-RPC errors.
	r = call(t, s, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"inspect_text","arguments":{}}}`)
	if r.Error != nil || r.Result["isError"] != true {
		t.Errorf("missing text: %+v", r)
	}
	r = call(t, s, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"add_dict_term","arguments":{"term":"x","type":"bogus"}}}`)
	if r.Result["isError"] != true {
		t.Errorf("bad type: %+v", r)
	}
	// Unknown tools are protocol errors (-32602).
	r = call(t, s, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"nope"}}`)
	if r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Errorf("unknown tool: %+v", r)
	}

	ro, _ := newTestServer(t, Options{ReadOnly: true})
	r = call(t, ro, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"add_dict_term","arguments":{"term":"x","correct":"y"}}}`)
	if r.Result["isError"] != true {
		t.Errorf("read-only add: %+v", r)
	}
}

func TestResources(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	r := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`)
	if len(r.Result["resources"].([]any)) != 3 {
		t.Errorf("resources = %v", r.Result)
	}
	r = call(t, s, `{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"go-text-lint://issue-types"}}`)
	c := r.Result["contents"].([]any)[0].(map[string]any)
	if c["mimeType"] != "application/json" || !strings.Contains(c["text"].(string), "kana_mix") {
		t.Errorf("contents = %v", c)
	}
	r = call(t, s, `{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"go-text-lint://nope"}}`)
	if r.Error == nil || r.Error.Code != codeResourceNotFound {
		t.Errorf("missing resource: %+v", r)
	}
}

func TestProtocolEdges(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	ctx := context.Background()
	if got := s.HandleMessage(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); got != nil {
		t.Errorf("notification got a reply: %s", got)
	}
	if got := s.HandleMessage(ctx, []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)); got != nil {
		t.Errorf("client response got a reply: %s", got)
	}
	if r := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"bogus"}`); r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Errorf("unknown method: %+v", r)
	}
	if r := call(t, s, `{"jsonrpc":"1.0","id":1,"method":"ping"}`); r.Error == nil || r.Error.Code != codeInvalidRequest {
		t.Errorf("bad version: %+v", r)
	}
	if r := call(t, s, `{not json`); r.Error == nil || r.Error.Code != codeParseError {
		t.Errorf("parse error: %+v", r)
	}
	if r := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); r.Error != nil || r.Result == nil {
		t.Errorf("ping: %+v", r)
	}

	raw := s.HandleMessage(ctx, []byte(`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":2,"method":"tools/list"}]`))
	var batch []rpcReply
	if err := json.Unmarshal(raw, &batch); err != nil || len(batch) != 2 {
		t.Errorf("batch = %s (%v)", raw, err)
	}
}

func post(t *testing.T, h http.Handler, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHTTPTransport(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	h := s.Handler()

	w := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("initialize: %d %s", w.Code, w.Header())
	}
	if w := post(t, h, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != 202 || w.Body.Len() != 0 {
		t.Errorf("notification: %d %q", w.Code, w.Body.String())
	}
	if w := post(t, h, `{oops`); w.Code != 400 {
		t.Errorf("parse error: %d", w.Code)
	}
	if w := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "MCP-Protocol-Version", "2000-01-01"); w.Code != 400 {
		t.Errorf("bad protocol header: %d", w.Code)
	}
	if w := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "MCP-Protocol-Version", "2025-06-18"); w.Code != 200 {
		t.Errorf("good protocol header: %d", w.Code)
	}

	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	if get.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", get.Code)
	}

	if w := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Origin", "https://evil.example"); w.Code != 403 {
		t.Errorf("foreign origin: %d", w.Code)
	}
	if w := post(t, h, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Origin", "http://localhost:3000"); w.Code != 200 {
		t.Errorf("localhost origin: %d", w.Code)
	}
	allowed, _ := newTestServer(t, Options{AllowedOrigins: []string{"https://app.example"}})
	if w := post(t, allowed.Handler(), `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Origin", "https://app.example"); w.Code != 200 {
		t.Errorf("allowed origin: %d", w.Code)
	}
}

func TestHTTPAuth(t *testing.T) {
	s, _ := newTestServer(t, Options{Token: "tok"})
	h := s.Handler()
	msg := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if w := post(t, h, msg); w.Code != 401 || w.Header().Get("WWW-Authenticate") == "" {
		t.Errorf("no token: %d", w.Code)
	}
	if w := post(t, h, msg, "Authorization", "Bearer nope"); w.Code != 401 {
		t.Errorf("wrong token: %d", w.Code)
	}
	if w := post(t, h, msg, "Authorization", "Bearer tok"); w.Code != 200 {
		t.Errorf("right token: %d", w.Code)
	}
}

func TestStdio(t *testing.T) {
	s, _ := newTestServer(t, Options{})
	in := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"inspect_text","arguments":{"text":"ＡＢＣ"}}}`,
	}, "\n"))
	var out bytes.Buffer
	if err := s.ServeStdio(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %q", lines)
	}
	var r rpcReply
	_ = json.Unmarshal([]byte(lines[1]), &r)
	if r.Result["structuredContent"].(map[string]any)["corrected"] != "ABC" {
		t.Errorf("reply = %s", lines[1])
	}
}
