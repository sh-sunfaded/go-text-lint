package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// OpenAICorrector asks the OpenAI Chat Completions API, or any server that
// implements it (set BaseURL).
type OpenAICorrector struct {
	APIKey  string
	Model   string
	BaseURL string
	Client  *http.Client
}

// Name implements Named.
func (o *OpenAICorrector) Name() string { return ProviderOpenAI }

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// SuggestCorrection implements AIProvider.
func (o *OpenAICorrector) SuggestCorrection(ctx context.Context, segment, issueType string) (*Correction, error) {
	original, err := Unmark(segment)
	if err != nil {
		return nil, err
	}
	system, user := BuildPrompt(segment, issueType)
	// response_format is left out on purpose: not every model (gpt-4
	// included) accepts it, and ParseCorrection copes with free text.
	body, err := json.Marshal(chatRequest{
		Model: o.Model,
		Messages: []chatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		Temperature: 0,
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+o.APIKey)

	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	var out chatResponse
	if err := doJSON(client, req, &out); err != nil {
		return nil, fmt.Errorf("openai: %w", err)
	}
	if out.Error != nil {
		return nil, fmt.Errorf("openai: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("openai: empty response")
	}
	c, err := ParseCorrection(out.Choices[0].Message.Content, original)
	if err != nil {
		return nil, fmt.Errorf("openai: %w", err)
	}
	return c, nil
}
