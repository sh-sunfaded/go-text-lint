package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/sh-sunfaded/go-text-lint/ai"
	"github.com/sh-sunfaded/go-text-lint/internal/service"
	"github.com/sh-sunfaded/go-text-lint/mcp"
)

func init() { gin.SetMode(gin.TestMode) }

type fakeProvider struct{}

func (fakeProvider) Name() string { return "fake" }

func (fakeProvider) SuggestCorrection(_ context.Context, segment, _ string) (*ai.Correction, error) {
	orig, err := ai.Unmark(segment)
	if err != nil {
		return nil, err
	}
	if orig == "选" {
		return &ai.Correction{Original: orig, Suggested: "選", Confidence: 0.9}, nil
	}
	return &ai.Correction{Original: orig, Suggested: orig, Confidence: 0.5}, nil
}

type testEnv struct {
	t      *testing.T
	router http.Handler
	svc    *service.Service
	root   string
}

func newEnv(t *testing.T, mutate func(*Config)) *testEnv {
	t.Helper()
	root := t.TempDir()
	cfg := Config{
		Port:         "0",
		AdminToken:   "admin-secret",
		FileRoot:     root,
		MaxFileBytes: 1 << 20,
		MaxBodyBytes: 1 << 16,
		UserDictPath: filepath.Join(t.TempDir(), "user_dict.txt"),
		AI:           ai.Config{Provider: "none"},
		EnableMCP:    true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var mh http.Handler
	if cfg.EnableMCP {
		mh = mcp.NewServer(svc, mcp.Options{Token: cfg.MCPToken}).Handler()
	}
	return &testEnv{t: t, router: newRouter(cfg, svc, mh, newLogger(io.Discard)), svc: svc, root: root}
}

func (e *testEnv) do(method, path, body string, header ...string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	var out map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("%s %s: response is not JSON: %q", method, path, w.Body.String())
		}
	}
	return w.Code, out
}

func TestHealth(t *testing.T) {
	e := newEnv(t, nil)
	code, body := e.do("GET", "/health", "")
	if code != 200 || body["status"] != "ok" || body["version"] != Version || body["ai_provider"] != "none" {
		t.Errorf("%d %v", code, body)
	}
}

func TestInspectSpecExample(t *testing.T) {
	e := newEnv(t, nil)
	code, body := e.do("POST", "/inspect", `{"text":"この文字は选です"}`)
	if code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	if body["corrected"] != "この文字は選です" {
		t.Errorf("corrected = %v", body["corrected"])
	}
	issues := body["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v", issues)
	}
	is := issues[0].(map[string]any)
	for k, want := range map[string]any{
		"type": "simplified_chinese", "original": "选", "suggested": "選",
		"position": 5.0, "confidence": 1.0, "action": "replace",
	} {
		if is[k] != want {
			t.Errorf("%s = %v, want %v", k, is[k], want)
		}
	}
	if _, ok := is["ai_suggestion"]; ok {
		t.Error("ai_suggestion present without AI")
	}
}

func TestInspectWithAI(t *testing.T) {
	e := newEnv(t, nil)
	e.svc.Corrector = &ai.Corrector{Provider: fakeProvider{}, MaxIssues: 10, Concurrency: 2, ApplyThreshold: 0.8}
	e.svc.AIName = "fake"

	_, body := e.do("POST", "/inspect", `{"text":"この文字は选です"}`)
	is := body["issues"].([]any)[0].(map[string]any)
	if is["ai_suggestion"] != "選" || is["confidence"] != 0.95 {
		t.Errorf("issue = %v", is)
	}

	_, body = e.do("POST", "/inspect", `{"text":"この文字は选です","ai":false}`)
	is = body["issues"].([]any)[0].(map[string]any)
	if _, ok := is["ai_suggestion"]; ok {
		t.Errorf("ai:false still called the AI: %v", is)
	}
}

func TestInspectErrors(t *testing.T) {
	e := newEnv(t, nil)
	for _, c := range []struct {
		body string
		code int
	}{
		{``, 400},
		{`{`, 400},
		{`{}`, 400},
		{`{"text":"a","min_confidence":5}`, 400},
		{`{"text":"a","types":["nope"]}`, 400},
		{`{"text":"` + strings.Repeat("あ", 1<<15) + `"}`, 413},
	} {
		if code, body := e.do("POST", "/inspect", c.body); code != c.code {
			t.Errorf("%.40q: %d %v, want %d", c.body, code, body, c.code)
		}
	}
	if code, _ := e.do("GET", "/nope", ""); code != 404 {
		t.Errorf("unknown route: %d", code)
	}
}

func TestInspectFile(t *testing.T) {
	e := newEnv(t, nil)
	if err := os.WriteFile(filepath.Join(e.root, "a.txt"), []byte("型番はＡＢＣ\u200Bです"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := e.do("POST", "/inspect-file", `{"path":"a.txt"}`)
	if code != 200 || body["corrected_content"] != "型番はABCです" || len(body["issues"].([]any)) != 2 {
		t.Errorf("%d %v", code, body)
	}
	for path, want := range map[string]int{"../x": 403, "/etc/passwd": 403, "missing.txt": 404, "": 400} {
		b, _ := json.Marshal(map[string]string{"path": path})
		if code, body := e.do("POST", "/inspect-file", string(b)); code != want {
			t.Errorf("%q: %d %v, want %d", path, code, body, want)
		}
	}

	off := newEnv(t, func(c *Config) { c.FileRoot = "" })
	if code, _ := off.do("POST", "/inspect-file", `{"path":"a.txt"}`); code != 403 {
		t.Errorf("disabled: %d", code)
	}
}

func TestDictEndpoints(t *testing.T) {
	e := newEnv(t, nil)
	code, body := e.do("GET", "/dict", "")
	if code != 200 || len(body["simp_table"].([]any)) < 100 || body["script_ranges"].(map[string]any)["cyrillic"] == "" {
		t.Fatalf("%d %v", code, body["script_ranges"])
	}
	if !containsString(body["simp_table"].([]any), "选→選") {
		t.Error("simp_table lacks 选→選")
	}

	term := `{"term":"ｸﾞﾙｰﾌﾟ","type":"full_width_alnum","correct":"グループ"}`
	if code, _ := e.do("POST", "/dict", term); code != 401 {
		t.Errorf("no token: %d", code)
	}
	if code, _ := e.do("POST", "/dict", term, "Authorization", "Bearer wrong"); code != 401 {
		t.Errorf("wrong token: %d", code)
	}
	if code, body := e.do("POST", "/dict", `{"term":"x","type":"bogus","correct":"y"}`, "Authorization", "Bearer admin-secret"); code != 400 {
		t.Errorf("bad type: %d %v", code, body)
	}
	code, body = e.do("POST", "/dict", term, "Authorization", "Bearer admin-secret")
	if code != 201 || body["success"] != true {
		t.Fatalf("%d %v", code, body)
	}
	_, body = e.do("POST", "/inspect", `{"text":"新しいｸﾞﾙｰﾌﾟを作る"}`)
	if body["corrected"] != "新しいグループを作る" {
		t.Errorf("added term not used: %v", body)
	}
	data, _ := os.ReadFile(e.svc.UserDictPath)
	if !bytes.Contains(data, []byte("ｸﾞﾙｰﾌﾟ→グループ")) {
		t.Errorf("user dict file = %q", data)
	}

	noAdmin := newEnv(t, func(c *Config) { c.AdminToken = "" })
	if code, _ := noAdmin.do("POST", "/dict", term, "Authorization", "Bearer "); code != 503 {
		t.Errorf("no ADMIN_TOKEN: %d", code)
	}
}

func TestMCPMountedOnMainRouter(t *testing.T) {
	e := newEnv(t, nil)
	code, body := e.do("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inspect_text","arguments":{"text":"この文字は选です"}}}`)
	if code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	sc := body["result"].(map[string]any)["structuredContent"].(map[string]any)
	if sc["corrected"] != "この文字は選です" {
		t.Errorf("structuredContent = %v", sc)
	}

	off := newEnv(t, func(c *Config) { c.EnableMCP = false })
	if code, _ := off.do("POST", "/mcp", `{}`); code != 404 {
		t.Errorf("MCP disabled but /mcp answered %d", code)
	}
}

func TestRunCheckAndVersion(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.md")
	good := filepath.Join(dir, "good.md")
	_ = os.WriteFile(bad, []byte("一行目\nこれは选です\n"), 0o600)
	_ = os.WriteFile(good, []byte("問題のない日本語です。\n"), 0o600)

	var out, errOut bytes.Buffer
	if code := run([]string{"--check", good}, nil, &out, &errOut); code != 0 {
		t.Errorf("good file: exit %d, %s", code, errOut.String())
	}
	out.Reset()
	if code := run([]string{"--check", bad}, nil, &out, &errOut); code != 1 {
		t.Errorf("bad file: exit %d", code)
	}
	if !strings.Contains(out.String(), "bad.md:2:4: simplified_chinese \"选\" → \"選\"") {
		t.Errorf("report = %q", out.String())
	}
	out.Reset()
	if code := run([]string{"--version"}, nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), Version) {
		t.Errorf("version: %d %q", code, out.String())
	}
	if code := run([]string{"stray-arg"}, nil, &out, &errOut); code != 2 {
		t.Errorf("stray argument: exit %d", code)
	}
}

func TestRunMCPStdio(t *testing.T) {
	t.Setenv("AI_PROVIDER", "none")
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n")
	var out, errOut bytes.Buffer
	if code := run([]string{"--mcp-stdio"}, in, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) || !strings.Contains(lines[1], "inspect_text") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestLoadConfig(t *testing.T) {
	t.Setenv("PORT", "9000")
	t.Setenv("ENABLE_MCP", "true")
	t.Setenv("MCP_PORT", "9000")
	t.Setenv("MCP_ALLOWED_ORIGINS", "https://a.example, https://b.example")
	t.Setenv("AI_PROVIDER", "none")
	cfg, err := LoadConfig(nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "9000" || !cfg.EnableMCP || cfg.MCPPort != "" || len(cfg.MCPAllowedOrigins) != 2 {
		t.Errorf("cfg = %+v", cfg)
	}
	cfg, err = LoadConfig([]string{"--port", "7000", "--mcp-port", "7001"}, io.Discard)
	if err != nil || cfg.Port != "7000" || cfg.MCPPort != "7001" {
		t.Errorf("flags: %+v %v", cfg, err)
	}
	t.Setenv("MAX_BODY_BYTES", "-1")
	if _, err := LoadConfig(nil, io.Discard); err == nil {
		t.Error("negative MAX_BODY_BYTES accepted")
	}
}

func containsString(list []any, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
