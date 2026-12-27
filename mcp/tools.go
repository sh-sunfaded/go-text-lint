package mcp

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/sh-sunfaded/go-text-lint/dictionaries"
	"github.com/sh-sunfaded/go-text-lint/internal/service"
	"github.com/sh-sunfaded/go-text-lint/lint"
)

// Tool is an MCP tool description.
type Tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func issueTypeNames() []string {
	out := make([]string, len(lint.AllTypes))
	for i, t := range lint.AllTypes {
		out[i] = string(t)
	}
	return out
}

func inspectOptionProps() map[string]any {
	return map[string]any{
		"min_confidence": map[string]any{
			"type":        "number",
			"minimum":     0,
			"maximum":     1,
			"description": "Drop issues below this confidence (0-1). Default 0.",
		},
		"types": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string", "enum": issueTypeNames()},
			"description": "Only report these issue types. Default: all.",
		},
	}
}

func withProps(base map[string]any, extra map[string]any) map[string]any {
	for k, v := range extra {
		base[k] = v
	}
	return base
}

func (s *Server) tools() []Tool {
	tools := []Tool{
		{
			Name:  "inspect_text",
			Title: "Inspect Japanese text",
			Description: "日本語テキストを検査し、簡体字・繁体字・ハングル・キリル文字の混入、全角英数、不可視文字、和文中のラテン文字を検出して修正案と修正後テキスト(corrected)を返す。" +
				" Checks Japanese text for corrupted or foreign characters and returns issues plus the corrected text.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": withProps(map[string]any{
					"text": map[string]any{"type": "string", "description": "Text to inspect."},
				}, inspectOptionProps()),
				"required": []string{"text"},
			},
			Annotations: map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
		{
			Name:  "inspect_file",
			Title: "Inspect a text file",
			Description: "サーバー側の FILE_ROOT 配下にある UTF-8 テキストファイルを検査し、問題点と修正後の内容(corrected_content)を返す。ファイル自体は変更しない。" +
				" Inspects a UTF-8 file under the server's FILE_ROOT; the file is not modified.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": withProps(map[string]any{
					"path": map[string]any{"type": "string", "description": "Path relative to FILE_ROOT, or absolute inside it."},
				}, inspectOptionProps()),
				"required": []string{"path"},
			},
			Annotations: map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
		{
			Name:        "get_dict",
			Title:       "Get dictionary",
			Description: "現在の辞書（簡体字・繁体字の対応表と追加語）とscript範囲を返す。 Returns the correction dictionary and script ranges.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Annotations: map[string]any{"readOnlyHint": true, "openWorldHint": false},
		},
	}
	if !s.opts.ReadOnly {
		tools = append(tools, Tool{
			Name:  "add_dict_term",
			Title: "Add dictionary term",
			Description: "辞書に語を追加する。以後の検査で term を検出し、correct に置き換える（correct を省略すると要確認として報告のみ）。" +
				" Adds a term to the dictionary; later inspections report it and replace it with correct.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"term":    map[string]any{"type": "string", "description": "Wrong form to detect, e.g. 选"},
					"type":    map[string]any{"type": "string", "enum": issueTypeNames(), "description": "Issue type. Default simplified_chinese."},
					"correct": map[string]any{"type": "string", "description": "Replacement, e.g. 選. Omit to only flag the term."},
				},
				"required": []string{"term"},
			},
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false},
		})
	}
	return tools
}

type inspectArgs struct {
	Text          *string  `json:"text"`
	Path          *string  `json:"path"`
	MinConfidence float64  `json:"min_confidence"`
	Types         []string `json:"types"`
}

type dictArgs struct {
	Term    string `json:"term"`
	Type    string `json:"type"`
	Correct string `json:"correct"`
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "tools/call needs a tool name"}
	}
	args := p.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}

	switch p.Name {
	case "inspect_text":
		var a inspectArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return toolError("invalid arguments: " + err.Error()), nil
		}
		if a.Text == nil {
			return toolError("text is required"), nil
		}
		res, err := s.svc.InspectText(ctx, *a.Text, service.InspectRequest{MinConfidence: a.MinConfidence, Types: a.Types})
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolResult(res), nil

	case "inspect_file":
		var a inspectArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return toolError("invalid arguments: " + err.Error()), nil
		}
		if a.Path == nil {
			return toolError("path is required"), nil
		}
		res, err := s.svc.InspectFile(ctx, *a.Path, service.InspectRequest{MinConfidence: a.MinConfidence, Types: a.Types})
		if err != nil {
			return toolError(err.Error()), nil
		}
		return toolResult(res), nil

	case "get_dict":
		return toolResult(map[string]any{
			"terms":         s.svc.Entries(),
			"script_ranges": dictionaries.ScriptRanges(),
		}), nil

	case "add_dict_term":
		if s.opts.ReadOnly {
			return toolError(service.ErrDictWriteDisabled.Error()), nil
		}
		var a dictArgs
		if err := json.Unmarshal(args, &a); err != nil {
			return toolError("invalid arguments: " + err.Error()), nil
		}
		e, err := s.svc.AddTerm(a.Term, a.Type, a.Correct)
		if err != nil && !errors.Is(err, service.ErrInvalidInput) && e.Term != "" {
			// Added in memory, not persisted.
			return toolResult(map[string]any{"success": true, "entry": e, "warning": err.Error()}), nil
		}
		if err != nil {
			return toolError(err.Error()), nil
		}
		s.log.Info("dictionary term added via MCP", "term", e.Term, "type", e.Type)
		return toolResult(map[string]any{"success": true, "entry": e}), nil
	}
	return nil, &rpcError{Code: codeInvalidParams, Message: "unknown tool: " + p.Name}
}

// toolResult returns v both as structured content and, for clients that
// only read text, as a JSON text block.
func toolResult(v any) map[string]any {
	text, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolError("encode result: " + err.Error())
	}
	var structured any
	_ = json.Unmarshal(text, &structured)
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(text)}},
		"structuredContent": structured,
		"isError":           false,
	}
}

func toolError(msg string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": msg}},
		"isError": true,
	}
}
