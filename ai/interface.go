// Package ai adds optional AI correction suggestions on top of the
// rule-based lint engine. Providers are interchangeable behind AIProvider:
// a local Ollama server (privacy-first, works offline) or the OpenAI API.
// With AI_PROVIDER=none the server runs on rules alone.
package ai

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// AIProvider suggests a correction for one problem in a piece of text.
//
// segment is the text around the problem, with the problematic part wrapped
// in MarkOpen and MarkClose (see Mark); issueType is a lint.IssueType such
// as "simplified_chinese".
type AIProvider interface {
	SuggestCorrection(ctx context.Context, segment, issueType string) (*Correction, error)
}

// Named is implemented by providers that can report their name.
type Named interface {
	Name() string
}

// Correction is a provider's answer. Suggested equal to Original means the
// provider sees nothing to fix.
type Correction struct {
	Original   string  `json:"original"`
	Suggested  string  `json:"suggested"`
	Confidence float64 `json:"confidence"`
}

// Provider names accepted by AI_PROVIDER.
const (
	ProviderNone   = "none"
	ProviderOllama = "ollama"
	ProviderOpenAI = "openai"
)

// Config selects and configures a provider.
type Config struct {
	Provider       string
	OllamaEndpoint string
	OllamaModel    string
	OpenAIAPIKey   string
	OpenAIModel    string
	OpenAIBaseURL  string
	// Timeout bounds one provider call.
	Timeout time.Duration
}

// Defaults from SPEC.md.
const (
	DefaultOllamaEndpoint = "http://localhost:11434"
	DefaultOllamaModel    = "llama3.2:3b"
	DefaultOpenAIModel    = "gpt-4"
	DefaultOpenAIBaseURL  = "https://api.openai.com/v1"
	DefaultTimeout        = 20 * time.Second
)

// ConfigFromEnv reads AI_PROVIDER, OLLAMA_ENDPOINT, OLLAMA_MODEL,
// OPENAI_API_KEY, OPENAI_MODEL, OPENAI_BASE_URL and AI_TIMEOUT.
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		Provider:       strings.ToLower(envOr("AI_PROVIDER", ProviderNone)),
		OllamaEndpoint: envOr("OLLAMA_ENDPOINT", DefaultOllamaEndpoint),
		OllamaModel:    envOr("OLLAMA_MODEL", DefaultOllamaModel),
		OpenAIAPIKey:   os.Getenv("OPENAI_API_KEY"),
		OpenAIModel:    envOr("OPENAI_MODEL", DefaultOpenAIModel),
		OpenAIBaseURL:  envOr("OPENAI_BASE_URL", DefaultOpenAIBaseURL),
		Timeout:        DefaultTimeout,
	}
	if v := os.Getenv("AI_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return cfg, fmt.Errorf("AI_TIMEOUT: invalid duration %q", v)
		}
		cfg.Timeout = d
	}
	return cfg, nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// NewProvider builds the provider cfg names. It returns (nil, nil) for
// "none".
func NewProvider(cfg Config) (AIProvider, error) {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	client := &http.Client{Timeout: timeout}

	switch cfg.Provider {
	case "", ProviderNone:
		return nil, nil
	case ProviderOllama:
		return &OllamaCorrector{
			Endpoint: strings.TrimRight(cfg.OllamaEndpoint, "/"),
			Model:    cfg.OllamaModel,
			Client:   client,
		}, nil
	case ProviderOpenAI:
		if cfg.OpenAIAPIKey == "" {
			return nil, fmt.Errorf("AI_PROVIDER=openai needs OPENAI_API_KEY")
		}
		return &OpenAICorrector{
			APIKey:  cfg.OpenAIAPIKey,
			Model:   cfg.OpenAIModel,
			BaseURL: strings.TrimRight(cfg.OpenAIBaseURL, "/"),
			Client:  client,
		}, nil
	}
	return nil, fmt.Errorf("unknown AI_PROVIDER %q (want ollama, openai or none)", cfg.Provider)
}

// ProviderName returns the provider's name, or "none" for nil.
func ProviderName(p AIProvider) string {
	if p == nil {
		return ProviderNone
	}
	if n, ok := p.(Named); ok {
		return n.Name()
	}
	return fmt.Sprintf("%T", p)
}
