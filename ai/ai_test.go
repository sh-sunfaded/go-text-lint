package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sh-sunfaded/go-text-lint/lint"
)

// mockProvider answers from a table keyed by the marked part of the segment.
type mockProvider struct {
	answers map[string]Correction
	err     error
	calls   atomic.Int32
}

func (m *mockProvider) Name() string { return "mock" }

func (m *mockProvider) SuggestCorrection(_ context.Context, segment, _ string) (*Correction, error) {
	m.calls.Add(1)
	if m.err != nil {
		return nil, m.err
	}
	orig, err := Unmark(segment)
	if err != nil {
		return nil, err
	}
	if a, ok := m.answers[orig]; ok {
		a.Original = orig
		return &a, nil
	}
	return &Correction{Original: orig, Suggested: orig, Confidence: 0.5}, nil
}

func inspect(t *testing.T, text string) lint.Result {
	t.Helper()
	table, err := lint.LoadDefaultTables()
	if err != nil {
		t.Fatal(err)
	}
	return lint.New(table).Inspect(text, lint.Options{})
}

func TestNewProviderSwitch(t *testing.T) {
	cases := []struct {
		cfg     Config
		name    string
		wantErr bool
	}{
		{Config{Provider: "none"}, "none", false},
		{Config{Provider: ""}, "none", false},
		{Config{Provider: "ollama", OllamaEndpoint: "http://x/", OllamaModel: "m"}, "ollama", false},
		{Config{Provider: "openai", OpenAIAPIKey: "k", OpenAIModel: "m"}, "openai", false},
		{Config{Provider: "openai"}, "", true},
		{Config{Provider: "bogus"}, "", true},
	}
	for _, c := range cases {
		p, err := NewProvider(c.cfg)
		if (err != nil) != c.wantErr {
			t.Errorf("%+v: err = %v", c.cfg, err)
			continue
		}
		if err == nil && ProviderName(p) != c.name {
			t.Errorf("%+v: name = %q, want %q", c.cfg, ProviderName(p), c.name)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	for _, k := range []string{"AI_PROVIDER", "OLLAMA_ENDPOINT", "OLLAMA_MODEL", "OPENAI_API_KEY", "OPENAI_MODEL", "OPENAI_BASE_URL", "AI_TIMEOUT"} {
		t.Setenv(k, "")
	}
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "none" || cfg.OllamaEndpoint != DefaultOllamaEndpoint || cfg.OllamaModel != "llama3.2:3b" || cfg.OpenAIModel != "gpt-4" {
		t.Errorf("defaults = %+v", cfg)
	}

	t.Setenv("AI_PROVIDER", "Ollama")
	t.Setenv("AI_TIMEOUT", "3s")
	cfg, err = ConfigFromEnv()
	if err != nil || cfg.Provider != "ollama" || cfg.Timeout != 3*time.Second {
		t.Errorf("cfg = %+v, err = %v", cfg, err)
	}
	t.Setenv("AI_TIMEOUT", "soon")
	if _, err := ConfigFromEnv(); err == nil {
		t.Error("bad AI_TIMEOUT accepted")
	}
}

func TestParseCorrection(t *testing.T) {
	cases := map[string]struct {
		reply     string
		suggested string
		conf      float64
		wantErr   bool
	}{
		"plain":      {`{"suggested":"選","confidence":0.9}`, "選", 0.9, false},
		"fenced":     {"```json\n{\"suggested\": \"選\", \"confidence\": 0.8}\n```", "選", 0.8, false},
		"chatter":    {`Sure! {"suggested":"選"} hope this helps`, "選", 0.5, false},
		"markers":    {`{"suggested":"⟦選⟧","confidence":2}`, "選", 1, false},
		"no json":    {`選`, "", 0, true},
		"no field":   {`{"answer":"選"}`, "", 0, true},
		"broken":     {`{"suggested":`, "", 0, true},
		"negative c": {`{"suggested":"選","confidence":-1}`, "選", 0, false},
	}
	for name, c := range cases {
		got, err := ParseCorrection(c.reply, "选")
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		if err == nil && (got.Suggested != c.suggested || got.Confidence != c.conf || got.Original != "选") {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestOllamaCorrector(t *testing.T) {
	var gotReq ollamaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"response": `{"suggested":"選","confidence":0.9}`,
			"done":     true,
		})
	}))
	defer srv.Close()

	p, _ := NewProvider(Config{Provider: "ollama", OllamaEndpoint: srv.URL + "/", OllamaModel: "llama3.2:3b"})
	c, err := p.SuggestCorrection(context.Background(), Mark("この文字は", "选", "です"), "simplified_chinese")
	if err != nil {
		t.Fatal(err)
	}
	if c.Suggested != "選" || c.Confidence != 0.9 || c.Original != "选" {
		t.Errorf("correction = %+v", c)
	}
	if gotReq.Model != "llama3.2:3b" || gotReq.Stream || gotReq.Format != "json" || !strings.Contains(gotReq.Prompt, "⟦选⟧") {
		t.Errorf("request = %+v", gotReq)
	}
}

func TestOllamaErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"model 'x' not found"}`))
	}))
	defer srv.Close()
	p := &OllamaCorrector{Endpoint: srv.URL, Model: "x"}
	_, err := p.SuggestCorrection(context.Background(), Mark("", "选", ""), "simplified_chinese")
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("err = %v", err)
	}
	if _, err := p.SuggestCorrection(context.Background(), "no marker", "x"); err == nil {
		t.Error("segment without marker accepted")
	}
}

func TestOpenAICorrector(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
			return
		}
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model != "gpt-4" || len(req.Messages) != 2 || req.Messages[0].Role != "system" {
			t.Errorf("request = %+v", req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"role": "assistant", "content": `{"suggested":"こんにちは","confidence":0.85}`,
			}}},
		})
	}))
	defer srv.Close()

	p, _ := NewProvider(Config{Provider: "openai", OpenAIAPIKey: "sk-test", OpenAIModel: "gpt-4", OpenAIBaseURL: srv.URL + "/v1"})
	c, err := p.SuggestCorrection(context.Background(), Mark("今日は", "안녕하세요", "です"), "korean")
	if err != nil {
		t.Fatal(err)
	}
	if c.Suggested != "こんにちは" || c.Confidence != 0.85 {
		t.Errorf("correction = %+v", c)
	}

	bad := &OpenAICorrector{APIKey: "wrong", Model: "gpt-4", BaseURL: srv.URL + "/v1"}
	if _, err := bad.SuggestCorrection(context.Background(), Mark("", "x", ""), "korean"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("err = %v", err)
	}
}

func TestCorrectorSpecExample(t *testing.T) {
	text := "この文字は选です"
	res := inspect(t, text)
	m := &mockProvider{answers: map[string]Correction{"选": {Suggested: "選", Confidence: 0.9}}}
	c, _ := NewCorrector(m)
	warnings := c.Enrich(context.Background(), text, &res)
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}
	is := res.Issues[0]
	if is.AISuggestion != "選" || is.Confidence != 0.95 || is.AIConfidence != 0.9 {
		t.Errorf("issue = %+v", is)
	}
	if res.Corrected != "この文字は選です" {
		t.Errorf("corrected = %q", res.Corrected)
	}
}

func TestCorrectorAppliesConfidentAIForReviewIssues(t *testing.T) {
	text := "今日は안녕하세요です。これはtestです"
	res := inspect(t, text)
	m := &mockProvider{answers: map[string]Correction{
		"안녕하세요": {Suggested: "こんにちは", Confidence: 0.9},
		"test":  {Suggested: "テスト", Confidence: 0.6}, // not confident enough
	}}
	c, _ := NewCorrector(m)
	c.Enrich(context.Background(), text, &res)
	if res.Corrected != "今日はこんにちはです。これはtestです" {
		t.Errorf("corrected = %q", res.Corrected)
	}
	for _, is := range res.Issues {
		switch is.Original {
		case "안녕하세요":
			if is.Action != lint.ActionReplace || is.Source != "script+ai" {
				t.Errorf("korean issue = %+v", is)
			}
		case "test":
			if is.Action != lint.ActionReview || is.AISuggestion != "テスト" {
				t.Errorf("kana_mix issue = %+v", is)
			}
		}
	}
}

func TestCorrectorUpgradesAgreedReview(t *testing.T) {
	text := "个人"
	res := inspect(t, text)
	if res.Issues[0].Action != lint.ActionReview {
		t.Fatalf("precondition: %+v", res.Issues[0])
	}
	m := &mockProvider{answers: map[string]Correction{"个": {Suggested: "個", Confidence: 0.95}}}
	c, _ := NewCorrector(m)
	c.Enrich(context.Background(), text, &res)
	if res.Corrected != "個人" {
		t.Errorf("corrected = %q (issue %+v)", res.Corrected, res.Issues[0])
	}
}

func TestCorrectorKeepsRuleOnDisagreement(t *testing.T) {
	text := "渡邊さん"
	res := inspect(t, text)
	m := &mockProvider{answers: map[string]Correction{"邊": {Suggested: "邊", Confidence: 0.9}}}
	c, _ := NewCorrector(m)
	c.Enrich(context.Background(), text, &res)
	if res.Corrected != text || !strings.Contains(res.Issues[0].Message, "修正不要") {
		t.Errorf("corrected = %q, issue = %+v", res.Corrected, res.Issues[0])
	}
}

func TestCorrectorFallbackOnError(t *testing.T) {
	text := "この文字は选です"
	res := inspect(t, text)
	m := &mockProvider{err: errors.New("connection refused")}
	c, _ := NewCorrector(m)
	warnings := c.Enrich(context.Background(), text, &res)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "connection refused") {
		t.Errorf("warnings = %v", warnings)
	}
	if res.Corrected != "この文字は選です" || res.Issues[0].Confidence != 1.0 {
		t.Errorf("rule result must survive: %+v", res)
	}
}

func TestCorrectorLimitsAndSkips(t *testing.T) {
	text := "ＡＢＣ\u200B选这们说"
	res := inspect(t, text)
	m := &mockProvider{}
	c, _ := NewCorrector(m)
	c.MaxIssues = 0
	warnings := c.Enrich(context.Background(), text, &res)
	if m.calls.Load() != 0 || len(warnings) != 1 {
		t.Errorf("calls = %d, warnings = %v", m.calls.Load(), warnings)
	}

	m2 := &mockProvider{}
	c2, _ := NewCorrector(m2)
	c2.Enrich(context.Background(), text, &res)
	// full_width_alnum and invisible are not sent; the Chinese span is one call.
	if m2.calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", m2.calls.Load())
	}
}

func TestCorrectorNilSafe(t *testing.T) {
	var c *Corrector
	res := inspect(t, "选")
	if w := c.Enrich(context.Background(), "选", &res); w != nil {
		t.Errorf("warnings = %v", w)
	}
	if c, err := NewCorrector(nil); c != nil || err != nil {
		t.Errorf("NewCorrector(nil) = %v, %v", c, err)
	}
}

func TestCorrectorEnv(t *testing.T) {
	t.Setenv("AI_MAX_ISSUES", "3")
	t.Setenv("AI_APPLY_THRESHOLD", "0.9")
	c, err := NewCorrector(&mockProvider{})
	if err != nil || c.MaxIssues != 3 || c.ApplyThreshold != 0.9 {
		t.Errorf("c = %+v, err = %v", c, err)
	}
	t.Setenv("AI_APPLY_THRESHOLD", "2")
	if _, err := NewCorrector(&mockProvider{}); err == nil {
		t.Error("bad threshold accepted")
	}
}

func TestSegmentContext(t *testing.T) {
	c := &Corrector{ContextRunes: 3}
	text := "一行目\nあいうえお选かきくけこ\n三行目"
	res := inspect(t, text)
	got := c.segment(text, res.Issues[0])
	if got != "うえお⟦选⟧かきく" {
		t.Errorf("segment = %q", got)
	}
	c.ContextRunes = 50
	if got := c.segment(text, res.Issues[0]); got != "あいうえお⟦选⟧かきくけこ" {
		t.Errorf("segment = %q", got)
	}
}
