package lint

import (
	"strings"
	"unicode/utf8"

	"github.com/sh-sunfaded/go-text-lint/dictionaries"
)

// Detector finds characters of scripts that do not belong in Japanese prose,
// using Unicode ranges (and, for hanzi, charset membership).
type Detector struct {
	runTypes []runType
}

type runType struct {
	t       IssueType
	ranges  dictionaries.Ranges
	conf    float64
	message string
}

// NewDetector returns a detector with the ranges of SPEC.md.
func NewDetector() *Detector {
	return &Detector{runTypes: []runType{
		{Korean, dictionaries.Korean, 0.9, "ハングル混入"},
		{Cyrillic, dictionaries.Cyrillic, 0.9, "キリル文字混入"},
		{FullWidthAlnum, dictionaries.FullWidthAlnum, 0.9, "全角英数 → 半角"},
	}}
}

// DetectScript reports runs of Hangul, Cyrillic and full-width alphanumerics,
// ideographs that look Chinese rather than Japanese, and Latin words wedged
// inside Japanese text (kana_mix).
func (d *Detector) DetectScript(text string) []Issue {
	var issues []Issue

	// Runs of a single foreign script.
	cur := -1 // index into d.runTypes of the open run
	runStart := 0
	closeRun := func(end int) {
		if cur < 0 {
			return
		}
		rt := d.runTypes[cur]
		is := Issue{
			Type:       rt.t,
			Original:   text[runStart:end],
			Confidence: rt.conf,
			Action:     ActionReview,
			Source:     SourceScript,
			Message:    rt.message,
			Start:      runStart,
			End:        end,
		}
		if rt.t == FullWidthAlnum {
			is.Suggested = toHalfWidth(is.Original)
			is.Action = ActionReplace
		}
		issues = append(issues, is)
		cur = -1
	}

	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		idx := -1
		if !isInvisible(r) {
			for k, rt := range d.runTypes {
				if rt.ranges.Contains(r) {
					idx = k
					break
				}
			}
		}
		if idx != cur {
			closeRun(i)
			if idx >= 0 {
				cur, runStart = idx, i
			}
		}

		if dictionaries.CJKIdeographs.Contains(r) {
			if t, conf, ok := classifyHanzi(r); ok {
				msg := "簡体字の可能性（日本語の文字集合にない字）"
				if t == TraditionalChinese {
					msg = "繁体字の可能性（日本語の文字集合にない字）"
				}
				issues = append(issues, Issue{
					Type:       t,
					Original:   text[i : i+size],
					Confidence: conf,
					Action:     ActionReview,
					Source:     SourceScript,
					Message:    msg,
					Start:      i,
					End:        i + size,
				})
			}
		}
		i += size
	}
	closeRun(len(text))

	issues = append(issues, detectKanaMix(text)...)
	return issues
}

func toHalfWidth(s string) string {
	var b strings.Builder
	for _, r := range s {
		if dictionaries.FullWidthAlnum.Contains(r) {
			r -= 0xFEE0
		}
		b.WriteRune(r)
	}
	return b.String()
}

// IsJapanese reports whether r is hiragana, katakana, a CJK ideograph or the
// iteration mark 々.
func IsJapanese(r rune) bool {
	return dictionaries.Hiragana.Contains(r) ||
		dictionaries.Katakana.Contains(r) ||
		dictionaries.CJKIdeographs.Contains(r) ||
		r == '々' || r == '〆'
}

// detectKanaMix reports Latin words directly between two Japanese characters,
// such as "これはtestです". Words with an upper-case ASCII letter (API, Go,
// JSON) are taken as deliberate and skipped, unless they contain non-ASCII
// Latin letters ("café"), which rarely belong in Japanese prose.
func detectKanaMix(text string) []Issue {
	var issues []Issue
	var prev rune = -1
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !dictionaries.Latin.Contains(r) {
			prev = r
			i += size
			continue
		}
		start := i
		hasUpper, hasNonASCII := false, false
		for i < len(text) {
			r2, sz := utf8.DecodeRuneInString(text[i:])
			if !dictionaries.Latin.Contains(r2) {
				break
			}
			if r2 >= 'A' && r2 <= 'Z' {
				hasUpper = true
			}
			if r2 >= 0x80 {
				hasNonASCII = true
			}
			i += sz
		}
		next, _ := utf8.DecodeRuneInString(text[i:])
		if i == len(text) {
			next = -1
		}
		if prev >= 0 && next >= 0 && IsJapanese(prev) && IsJapanese(next) && (!hasUpper || hasNonASCII) {
			conf := 0.4
			if hasNonASCII {
				conf = 0.7
			}
			issues = append(issues, Issue{
				Type:       KanaMix,
				Original:   text[start:i],
				Confidence: conf,
				Action:     ActionReview,
				Source:     SourceScript,
				Message:    "和文中にラテン文字の語が挟まっています",
				Start:      start,
				End:        i,
			})
		}
		prev = 'a' // the run itself is Latin
	}
	return issues
}
