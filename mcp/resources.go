package mcp

import (
	"encoding/json"

	"github.com/sh-sunfaded/go-text-lint/dictionaries"
	"github.com/sh-sunfaded/go-text-lint/lint"
)

// Resource URIs.
const (
	uriDict         = "go-text-lint://dict"
	uriScriptRanges = "go-text-lint://script-ranges"
	uriIssueTypes   = "go-text-lint://issue-types"
)

func resourceList() []map[string]any {
	return []map[string]any{
		{
			"uri":         uriDict,
			"name":        "dict",
			"title":       "Correction dictionary",
			"description": "All dictionary entries (built-in simplified/traditional Chinese tables and user terms).",
			"mimeType":    "application/json",
		},
		{
			"uri":         uriScriptRanges,
			"name":        "script-ranges",
			"title":       "Script ranges",
			"description": "Unicode ranges used by each check.",
			"mimeType":    "application/json",
		},
		{
			"uri":         uriIssueTypes,
			"name":        "issue-types",
			"title":       "Issue types",
			"description": "The seven issue types and what they mean.",
			"mimeType":    "application/json",
		},
	}
}

func (s *Server) readResource(params json.RawMessage) (any, *rpcError) {
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.URI == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "resources/read needs a uri"}
	}

	var v any
	switch p.URI {
	case uriDict:
		v = s.svc.Entries()
	case uriScriptRanges:
		v = dictionaries.ScriptRanges()
	case uriIssueTypes:
		types := make([]map[string]string, 0, len(lint.AllTypes))
		for _, t := range lint.AllTypes {
			types = append(types, map[string]string{"type": string(t), "description": lint.TypeDescriptions[t]})
		}
		v = types
	default:
		return nil, &rpcError{Code: codeResourceNotFound, Message: "resource not found", Data: map[string]string{"uri": p.URI}}
	}

	text, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, &rpcError{Code: codeInternalError, Message: err.Error()}
	}
	return map[string]any{
		"contents": []map[string]any{{"uri": p.URI, "mimeType": "application/json", "text": string(text)}},
	}, nil
}
