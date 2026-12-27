package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// OllamaCorrector asks a local Ollama server (POST /api/generate).
type OllamaCorrector struct {
	Endpoint string
	Model    string
	Client   *http.Client
}

// Name implements Named.
func (o *OllamaCorrector) Name() string { return ProviderOllama }

type ollamaRequest struct {
	Model   string         `json:"model"`
	System  string         `json:"system"`
	Prompt  string         `json:"prompt"`
	Stream  bool           `json:"stream"`
	Format  string         `json:"format"`
	Options map[string]any `json:"options,omitempty"`
}

type ollamaResponse struct {
	Response string `json:"response"`
	Error    string `json:"error"`
}

// SuggestCorrection implements AIProvider.
func (o *OllamaCorrector) SuggestCorrection(ctx context.Context, segment, issueType string) (*Correction, error) {
	original, err := Unmark(segment)
	if err != nil {
		return nil, err
	}
	system, user := BuildPrompt(segment, issueType)
	body, err := json.Marshal(ollamaRequest{
		Model:   o.Model,
		System:  system,
		Prompt:  user,
		Stream:  false,
		Format:  "json",
		Options: map[string]any{"temperature": 0},
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.Endpoint+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	var out ollamaResponse
	if err := doJSON(o.client(), req, &out); err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("ollama: %s", out.Error)
	}
	c, err := ParseCorrection(out.Response, original)
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	return c, nil
}

func (o *OllamaCorrector) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return http.DefaultClient
}

// maxResponseBytes bounds what is read from a provider.
const maxResponseBytes = 1 << 20

// doJSON sends req and decodes a JSON response into out. A non-2xx status is
// an error carrying the start of the body.
func doJSON(c *http.Client, req *http.Request, out any) error {
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 200))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
