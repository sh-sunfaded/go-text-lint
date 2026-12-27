package ai

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sh-sunfaded/go-text-lint/lint"
)

// Corrector enriches lint issues with AI suggestions. The rule-based result
// always stands on its own: a failing or slow provider only adds warnings.
type Corrector struct {
	Provider AIProvider
	// MaxIssues caps provider calls per inspection (AI_MAX_ISSUES).
	MaxIssues int
	// Concurrency caps parallel provider calls.
	Concurrency int
	// ContextRunes is how many characters of context go on each side.
	ContextRunes int
	// ApplyThreshold is the AI confidence at which an issue that the rules
	// could not fix is fixed with the AI's suggestion (AI_APPLY_THRESHOLD).
	ApplyThreshold float64
}

// Defaults for a Corrector.
const (
	DefaultMaxIssues      = 20
	DefaultConcurrency    = 4
	DefaultContextRunes   = 20
	DefaultApplyThreshold = 0.8
	maxWarnings           = 5
)

// NewCorrector returns a corrector with default limits, overridden by
// AI_MAX_ISSUES and AI_APPLY_THRESHOLD when set. A nil provider gives a nil
// corrector.
func NewCorrector(p AIProvider) (*Corrector, error) {
	if p == nil {
		return nil, nil
	}
	c := &Corrector{
		Provider:       p,
		MaxIssues:      DefaultMaxIssues,
		Concurrency:    DefaultConcurrency,
		ContextRunes:   DefaultContextRunes,
		ApplyThreshold: DefaultApplyThreshold,
	}
	if v := os.Getenv("AI_MAX_ISSUES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("AI_MAX_ISSUES: invalid value %q", v)
		}
		c.MaxIssues = n
	}
	if v := os.Getenv("AI_APPLY_THRESHOLD"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 || f > 1 {
			return nil, fmt.Errorf("AI_APPLY_THRESHOLD: invalid value %q (want 0-1)", v)
		}
		c.ApplyThreshold = f
	}
	return c, nil
}

// wantsAI reports whether the provider can add anything for t. Invisible
// characters and full-width alphanumerics have exact rule-based fixes.
func wantsAI(t lint.IssueType) bool {
	return t != lint.Invisible && t != lint.FullWidthAlnum
}

// Enrich asks the provider about each eligible issue of res (which must come
// from inspecting text), updates the issues and res.Corrected, and returns
// warnings for calls that failed or were skipped.
func (c *Corrector) Enrich(ctx context.Context, text string, res *lint.Result) []string {
	if c == nil || c.Provider == nil || res == nil {
		return nil
	}
	var targets []int
	for i, is := range res.Issues {
		if wantsAI(is.Type) {
			targets = append(targets, i)
		}
	}
	var warnings []string
	if c.MaxIssues >= 0 && len(targets) > c.MaxIssues {
		warnings = append(warnings, fmt.Sprintf("ai: %d issue(s) beyond AI_MAX_ISSUES=%d were not sent to the AI", len(targets)-c.MaxIssues, c.MaxIssues))
		targets = targets[:c.MaxIssues]
	}

	conc := c.Concurrency
	if conc <= 0 {
		conc = 1
	}
	sem := make(chan struct{}, conc)
	results := make([]*Correction, len(targets))
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for k, idx := range targets {
		wg.Add(1)
		go func(k, idx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errs[k] = ctx.Err()
				return
			}
			is := res.Issues[idx]
			segment := c.segment(text, is)
			results[k], errs[k] = c.Provider.SuggestCorrection(ctx, segment, string(is.Type))
		}(k, idx)
	}
	wg.Wait()

	failed := 0
	for k, idx := range targets {
		if errs[k] != nil {
			failed++
			if failed <= maxWarnings {
				is := res.Issues[idx]
				warnings = append(warnings, fmt.Sprintf("ai: %s at position %d: %v", is.Type, is.Position, errs[k]))
			}
			continue
		}
		c.merge(&res.Issues[idx], results[k])
	}
	if failed > maxWarnings {
		warnings = append(warnings, fmt.Sprintf("ai: %d more call(s) failed", failed-maxWarnings))
	}
	res.Corrected = lint.Apply(text, res.Issues)
	return warnings
}

// merge folds an AI correction into a rule-based issue.
//
//   - The AI agrees with the rule's suggestion: confidence becomes the mean
//     of both, and a rule-only "review" is upgraded to "replace" when the AI
//     is confident.
//   - The rule had no suggestion: a confident AI suggestion is applied.
//   - The AI disagrees or sees nothing to fix: the rule result is kept and the
//     AI's view is recorded for the reader.
func (c *Corrector) merge(is *lint.Issue, corr *Correction) {
	if corr == nil {
		return
	}
	is.AISuggestion = corr.Suggested
	is.AIConfidence = corr.Confidence
	confident := corr.Confidence >= c.ApplyThreshold

	switch {
	case corr.Suggested == is.Original:
		is.Message = joinMsg(is.Message, "AIは修正不要と判断")
	case is.Suggested == "" || is.Suggested == is.Original:
		is.Confidence = round2((is.Confidence + corr.Confidence) / 2)
		if confident && is.Action == lint.ActionReview && corr.Suggested != "" {
			is.Suggested = corr.Suggested
			is.Action = lint.ActionReplace
			is.Source += "+" + lint.SourceAI
		}
	case corr.Suggested == is.Suggested:
		is.Confidence = round2((is.Confidence + corr.Confidence) / 2)
		if confident && is.Action == lint.ActionReview {
			is.Action = lint.ActionReplace
			is.Source += "+" + lint.SourceAI
		}
	default:
		is.Message = joinMsg(is.Message, "AIは別の修正を提案: "+corr.Suggested)
	}
}

// segment returns the issue with up to ContextRunes characters on each side,
// not crossing line breaks.
func (c *Corrector) segment(text string, is lint.Issue) string {
	n := c.ContextRunes
	if n <= 0 {
		n = DefaultContextRunes
	}
	start := is.Start
	for k := 0; k < n && start > 0; k++ {
		r, size := utf8.DecodeLastRuneInString(text[:start])
		if r == '\n' {
			break
		}
		start -= size
	}
	end := is.End
	for k := 0; k < n && end < len(text); k++ {
		r, size := utf8.DecodeRuneInString(text[end:])
		if r == '\n' {
			break
		}
		end += size
	}
	return Mark(text[start:is.Start], text[is.Start:is.End], text[is.End:end])
}

func joinMsg(a, b string) string {
	if a == "" {
		return b
	}
	return strings.TrimSpace(a) + "／" + b
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }
