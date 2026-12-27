// Package service is the use-case layer shared by the HTTP API and the MCP
// server: it runs the lint engine, asks the AI provider, reads files under
// an allowed root and manages the dictionary.
package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sh-sunfaded/go-text-lint/ai"
	"github.com/sh-sunfaded/go-text-lint/dictionaries"
	"github.com/sh-sunfaded/go-text-lint/lint"
)

// Errors that callers map to HTTP statuses or MCP tool errors.
var (
	ErrInvalidInput      = errors.New("invalid input")
	ErrFileAccessOff     = errors.New("file inspection is disabled: set FILE_ROOT to allow it")
	ErrOutsideRoot       = errors.New("path is outside FILE_ROOT")
	ErrNotFound          = errors.New("file not found")
	ErrTooLarge          = errors.New("input is too large")
	ErrDictWriteDisabled = errors.New("dictionary updates are disabled")
)

// Service bundles the engine and its configuration.
type Service struct {
	Linter    *lint.Linter
	Corrector *ai.Corrector // nil when AI_PROVIDER=none
	AIName    string
	Version   string

	// FileRoot is the only directory /inspect-file may read. Empty disables
	// file inspection.
	FileRoot string
	// MaxFileBytes caps the size of an inspected file.
	MaxFileBytes int64
	// MaxTextBytes caps the size of an inspected text.
	MaxTextBytes int
	// UserDictPath, when set, receives terms added at run time.
	UserDictPath string

	dictMu sync.Mutex
}

// InspectRequest holds the options shared by text and file inspection.
type InspectRequest struct {
	MinConfidence float64
	Types         []string
	// NoAI skips the AI provider for this call.
	NoAI bool
}

// TextResult is the response of /inspect and inspect_text.
type TextResult struct {
	Issues    []lint.Issue `json:"issues"`
	Corrected string       `json:"corrected"`
	Warnings  []string     `json:"warnings,omitempty"`
}

// FileResult is the response of /inspect-file and inspect_file.
type FileResult struct {
	Path             string       `json:"path"`
	Issues           []lint.Issue `json:"issues"`
	CorrectedContent string       `json:"corrected_content"`
	Warnings         []string     `json:"warnings,omitempty"`
}

func (r InspectRequest) options() (lint.Options, error) {
	if r.MinConfidence < 0 || r.MinConfidence > 1 {
		return lint.Options{}, fmt.Errorf("%w: min_confidence must be between 0 and 1", ErrInvalidInput)
	}
	opts := lint.Options{MinConfidence: r.MinConfidence}
	for _, s := range r.Types {
		t, err := lint.ParseIssueType(s)
		if err != nil {
			return lint.Options{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		opts.Types = append(opts.Types, t)
	}
	return opts, nil
}

// InspectText lints text and, when a provider is configured, enriches the
// issues with AI suggestions.
func (s *Service) InspectText(ctx context.Context, text string, req InspectRequest) (TextResult, error) {
	if s.MaxTextBytes > 0 && len(text) > s.MaxTextBytes {
		return TextResult{}, fmt.Errorf("%w: text is %d bytes, limit is %d", ErrTooLarge, len(text), s.MaxTextBytes)
	}
	res, warnings, err := s.inspect(ctx, text, req)
	if err != nil {
		return TextResult{}, err
	}
	return TextResult{Issues: res.Issues, Corrected: res.Corrected, Warnings: warnings}, nil
}

func (s *Service) inspect(ctx context.Context, text string, req InspectRequest) (lint.Result, []string, error) {
	opts, err := req.options()
	if err != nil {
		return lint.Result{}, nil, err
	}
	res := s.Linter.Inspect(text, opts)
	var warnings []string
	if s.Corrector != nil && !req.NoAI {
		warnings = s.Corrector.Enrich(ctx, text, &res)
	}
	return res, warnings, nil
}

// InspectFile lints a file under FileRoot. path may be absolute (inside the
// root) or relative to the root.
func (s *Service) InspectFile(ctx context.Context, path string, req InspectRequest) (FileResult, error) {
	data, rel, err := s.readFile(path)
	if err != nil {
		return FileResult{}, err
	}
	res, warnings, err := s.inspect(ctx, string(data), req)
	if err != nil {
		return FileResult{}, err
	}
	return FileResult{Path: rel, Issues: res.Issues, CorrectedContent: res.Corrected, Warnings: warnings}, nil
}

func (s *Service) readFile(path string) ([]byte, string, error) {
	if s.FileRoot == "" {
		return nil, "", ErrFileAccessOff
	}
	if strings.TrimSpace(path) == "" {
		return nil, "", fmt.Errorf("%w: path is empty", ErrInvalidInput)
	}
	rootAbs, err := filepath.Abs(s.FileRoot)
	if err != nil {
		return nil, "", err
	}
	rel := path
	if filepath.IsAbs(path) {
		rel, err = filepath.Rel(rootAbs, filepath.Clean(path))
		if err != nil {
			return nil, "", ErrOutsideRoot
		}
	}
	rel = filepath.Clean(rel)
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, "", ErrOutsideRoot
	}

	// os.Root refuses any path, symlinks included, that leaves the root.
	root, err := os.OpenRoot(rootAbs)
	if err != nil {
		return nil, "", fmt.Errorf("open FILE_ROOT: %w", err)
	}
	defer root.Close()
	f, err := root.Open(rel)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, "", ErrNotFound
	case err != nil:
		if strings.Contains(err.Error(), "escapes from parent") {
			return nil, "", ErrOutsideRoot
		}
		return nil, "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if !st.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%w: not a regular file", ErrInvalidInput)
	}
	limit := s.MaxFileBytes
	if limit <= 0 {
		limit = 1 << 20
	}
	if st.Size() > limit {
		return nil, "", fmt.Errorf("%w: file is %d bytes, limit is %d", ErrTooLarge, st.Size(), limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > limit {
		return nil, "", fmt.Errorf("%w: limit is %d bytes", ErrTooLarge, limit)
	}
	return data, filepath.ToSlash(rel), nil
}

// DictResult is the response of GET /dict.
type DictResult struct {
	SimpTable    []string          `json:"simp_table"`
	TradTable    []string          `json:"trad_table"`
	UserTerms    []lint.Entry      `json:"user_terms"`
	Total        int               `json:"total"`
	ScriptRanges map[string]string `json:"script_ranges"`
}

// Dict returns the dictionary in the shape of SPEC.md's GET /dict.
func (s *Service) Dict() DictResult {
	out := DictResult{
		SimpTable:    []string{},
		TradTable:    []string{},
		UserTerms:    []lint.Entry{},
		ScriptRanges: dictionaries.ScriptRanges(),
	}
	for _, e := range s.Linter.Table().Entries() {
		out.Total++
		switch {
		case !e.Builtin:
			out.UserTerms = append(out.UserTerms, e)
		case e.Type == lint.TraditionalChinese:
			out.TradTable = append(out.TradTable, e.String())
		default:
			out.SimpTable = append(out.SimpTable, e.String())
		}
	}
	return out
}

// Entries returns every dictionary entry.
func (s *Service) Entries() []lint.Entry { return s.Linter.Table().Entries() }

// AddTerm adds a user term, appending it to UserDictPath when set. typ
// defaults to simplified_chinese; an empty correct marks the term for
// review only.
func (s *Service) AddTerm(term, typ, correct string) (lint.Entry, error) {
	if typ == "" {
		typ = string(lint.SimplifiedChinese)
	}
	t, err := lint.ParseIssueType(typ)
	if err != nil {
		return lint.Entry{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	s.dictMu.Lock()
	defer s.dictMu.Unlock()
	e, err := s.Linter.Table().Add(term, correct, t)
	if err != nil {
		return lint.Entry{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if s.UserDictPath != "" {
		f, err := os.OpenFile(s.UserDictPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return e, fmt.Errorf("term added in memory but not saved: %w", err)
		}
		defer f.Close()
		if _, err := fmt.Fprintln(f, e.Line()); err != nil {
			return e, fmt.Errorf("term added in memory but not saved: %w", err)
		}
	}
	return e, nil
}
