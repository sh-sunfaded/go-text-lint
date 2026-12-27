// Package lint is the core inspection engine of go-text-lint. It needs no AI:
// every issue it reports comes from dictionaries, Unicode ranges and charset
// membership, so results are deterministic and fast.
package lint

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// IssueType is one of the seven kinds of text corruption in SPEC.md.
type IssueType string

const (
	SimplifiedChinese  IssueType = "simplified_chinese"
	TraditionalChinese IssueType = "traditional_chinese"
	Korean             IssueType = "korean"
	Cyrillic           IssueType = "cyrillic"
	FullWidthAlnum     IssueType = "full_width_alnum"
	Invisible          IssueType = "invisible"
	KanaMix            IssueType = "kana_mix"
)

// AllTypes lists every issue type in display order.
var AllTypes = []IssueType{
	SimplifiedChinese, TraditionalChinese, Korean, Cyrillic,
	FullWidthAlnum, Invisible, KanaMix,
}

// TypeDescriptions describes each issue type (Japanese, as in SPEC.md).
var TypeDescriptions = map[IssueType]string{
	SimplifiedChinese:  "簡体字混入（SIMP表照合 + 文字集合判定）",
	TraditionalChinese: "繁体字混入（繁体字表照合 + 文字集合判定）",
	Korean:             "ハングル混入",
	Cyrillic:           "キリル文字混入",
	FullWidthAlnum:     "全角英数",
	Invisible:          "不可視文字・置換文字（U+FFFD）・制御文字",
	KanaMix:            "和文中のラテン文字混入",
}

// ParseIssueType validates s as an issue type.
func ParseIssueType(s string) (IssueType, error) {
	for _, t := range AllTypes {
		if string(t) == s {
			return t, nil
		}
	}
	return "", fmt.Errorf("unknown issue type %q", s)
}

// Action tells what the corrected text does with an issue.
type Action string

const (
	// ActionReplace replaces Original with Suggested.
	ActionReplace Action = "replace"
	// ActionDelete removes Original.
	ActionDelete Action = "delete"
	// ActionReview leaves the text unchanged: a person or the AI layer must
	// decide.
	ActionReview Action = "review"
)

// Source names the detector that produced an issue.
const (
	SourceDictionary = "dictionary"
	SourceScript     = "script"
	SourceInvisible  = "invisible"
	SourceAI         = "ai"
)

// Issue is one detected problem.
//
// Position is the 0-based offset in Unicode code points (runes) from the
// start of the text; Line and Column are 1-based, Column counted in runes.
type Issue struct {
	Type         IssueType `json:"type"`
	Original     string    `json:"original"`
	Suggested    string    `json:"suggested"`
	Position     int       `json:"position"`
	Length       int       `json:"length"`
	Line         int       `json:"line"`
	Column       int       `json:"column"`
	Confidence   float64   `json:"confidence"`
	Action       Action    `json:"action"`
	Source       string    `json:"source"`
	Message      string    `json:"message,omitempty"`
	AISuggestion string    `json:"ai_suggestion,omitempty"`
	AIConfidence float64   `json:"ai_confidence,omitempty"`

	// Start and End are byte offsets into the inspected text.
	Start int `json:"-"`
	End   int `json:"-"`
}

// Result is the outcome of an inspection.
type Result struct {
	Issues    []Issue `json:"issues"`
	Corrected string  `json:"corrected"`
}

// Options filter the issues an inspection returns.
type Options struct {
	// MinConfidence drops issues whose confidence is below it.
	MinConfidence float64
	// Types keeps only these issue types; empty means all.
	Types []IssueType
}

func (o Options) wants(is Issue) bool {
	if is.Confidence < o.MinConfidence {
		return false
	}
	if len(o.Types) == 0 {
		return true
	}
	for _, t := range o.Types {
		if t == is.Type {
			return true
		}
	}
	return false
}

// priority orders overlapping issues: lower wins.
func priority(is Issue) int {
	switch is.Source {
	case SourceInvisible:
		return 0
	case SourceDictionary:
		return 1
	default:
		return 2
	}
}

// resolveOverlaps keeps, for every stretch of text, only the issue with the
// best priority (then the longest, then the earliest), and returns the result
// sorted by position.
func resolveOverlaps(issues []Issue) []Issue {
	sort.SliceStable(issues, func(i, j int) bool {
		pi, pj := priority(issues[i]), priority(issues[j])
		if pi != pj {
			return pi < pj
		}
		li, lj := issues[i].End-issues[i].Start, issues[j].End-issues[j].Start
		if li != lj {
			return li > lj
		}
		return issues[i].Start < issues[j].Start
	})
	var kept []Issue
	for _, is := range issues {
		overlaps := false
		for _, k := range kept {
			if is.Start < k.End && k.Start < is.End {
				overlaps = true
				break
			}
		}
		if !overlaps {
			kept = append(kept, is)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].Start < kept[j].Start })
	return kept
}

// ReplaceThreshold is the confidence a dictionary or merged Chinese issue
// needs before the corrected text applies it on its own.
const ReplaceThreshold = 0.8

// mergeAdjacent joins touching Chinese issues of the same type into one span,
// so that "这个问题" is one issue ("這個問題") instead of four.
//
// The span's confidence is the mean of its characters' confidences, so a
// character that is also a Japanese kanji (个) is fixed when it sits among
// clearly Chinese ones, but not on its own (渡邊 stays a name to review). The
// span is replaced only when every character has a suggestion and the mean
// reaches ReplaceThreshold.
func mergeAdjacent(text string, issues []Issue) []Issue {
	var out []Issue
	for i := 0; i < len(issues); {
		j := i + 1
		for j < len(issues) && mergeable(issues[j-1], issues[j]) {
			j++
		}
		if j-i == 1 {
			out = append(out, issues[i])
			i = j
			continue
		}

		span := issues[i]
		span.End = issues[j-1].End
		span.Original = text[span.Start:span.End]
		var sb strings.Builder
		sum, complete := 0.0, true
		for _, m := range issues[i:j] {
			sum += m.Confidence
			if m.Suggested == "" {
				complete = false
				sb.WriteString(m.Original)
			} else {
				sb.WriteString(m.Suggested)
			}
			if m.Source != span.Source {
				span.Source = SourceDictionary + "+" + SourceScript
			}
		}
		span.Suggested = sb.String()
		span.Confidence = roundConf(sum / float64(j-i))
		span.Action = ActionReview
		if complete && span.Confidence >= ReplaceThreshold {
			span.Action = ActionReplace
		}
		span.Message = mergedMessage(span.Type, complete)
		out = append(out, span)
		i = j
	}
	return out
}

func mergeable(prev, next Issue) bool {
	return prev.End == next.Start && prev.Type == next.Type &&
		(next.Type == SimplifiedChinese || next.Type == TraditionalChinese)
}

func roundConf(c float64) float64 { return float64(int(c*100+0.5)) / 100 }

func mergedMessage(t IssueType, complete bool) string {
	label := "簡体字"
	if t == TraditionalChinese {
		label = "繁体字"
	}
	if !complete {
		return label + "の連続（一部は辞書に対応表なし・要確認）"
	}
	return label + "の連続"
}

// locate fills Position, Length, Line and Column from the byte offsets.
// issues must be sorted by Start and must not overlap.
func locate(text string, issues []Issue) {
	runeIdx, line, col, b := 0, 1, 1, 0
	for i := range issues {
		for b < issues[i].Start {
			r, size := utf8.DecodeRuneInString(text[b:])
			b += size
			runeIdx++
			if r == '\n' {
				line++
				col = 1
			} else {
				col++
			}
		}
		issues[i].Position = runeIdx
		issues[i].Line = line
		issues[i].Column = col
		issues[i].Length = utf8.RuneCountInString(text[issues[i].Start:issues[i].End])
	}
}

// Apply returns text with every replace/delete issue applied. issues must
// carry valid byte offsets into text. Invalid UTF-8 left in the output is
// replaced by U+FFFD.
func Apply(text string, issues []Issue) string {
	sorted := make([]Issue, len(issues))
	copy(sorted, issues)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })

	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, is := range sorted {
		if is.Start < last || is.End > len(text) || is.Start > is.End {
			continue // overlapping or stale offsets: skip rather than corrupt
		}
		switch is.Action {
		case ActionReplace:
			b.WriteString(text[last:is.Start])
			b.WriteString(is.Suggested)
			last = is.End
		case ActionDelete:
			b.WriteString(text[last:is.Start])
			last = is.End
		}
	}
	b.WriteString(text[last:])
	return strings.ToValidUTF8(b.String(), "\uFFFD")
}
