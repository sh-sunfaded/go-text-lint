// Package dictionaries holds the built-in correction tables and the Unicode
// script ranges used by the lint engine.
//
// The default tables are embedded into the binary with go:embed, so the
// server works the same way in a local build, a Docker image and Cloud Run.
package dictionaries

import (
	"fmt"
	"strings"
)

// Range is an inclusive range of Unicode code points.
type Range struct {
	Lo, Hi rune
}

// Contains reports whether r is inside the range.
func (rg Range) Contains(r rune) bool { return r >= rg.Lo && r <= rg.Hi }

// String formats the range as "U+XXXX-U+YYYY".
func (rg Range) String() string {
	if rg.Lo == rg.Hi {
		return fmt.Sprintf("U+%04X", rg.Lo)
	}
	return fmt.Sprintf("U+%04X-U+%04X", rg.Lo, rg.Hi)
}

// Ranges is a set of code point ranges.
type Ranges []Range

// Contains reports whether r is inside any of the ranges.
func (rs Ranges) Contains(r rune) bool {
	for _, rg := range rs {
		if rg.Contains(r) {
			return true
		}
	}
	return false
}

// String formats the ranges as a comma separated list.
func (rs Ranges) String() string {
	parts := make([]string, len(rs))
	for i, rg := range rs {
		parts[i] = rg.String()
	}
	return strings.Join(parts, ", ")
}

var (
	// Hangul: Jamo, Compatibility Jamo, Jamo Extended-A/B and Syllables.
	Korean = Ranges{
		{0x1100, 0x11FF},
		{0x3130, 0x318F},
		{0xA960, 0xA97F},
		{0xAC00, 0xD7A3},
		{0xD7B0, 0xD7FF},
	}

	// Cyrillic and Cyrillic Supplement.
	Cyrillic = Ranges{
		{0x0400, 0x04FF},
		{0x0500, 0x052F},
	}

	// Full-width digits, upper-case and lower-case Latin letters.
	FullWidthAlnum = Ranges{
		{0xFF10, 0xFF19},
		{0xFF21, 0xFF3A},
		{0xFF41, 0xFF5A},
	}

	// CJK Unified Ideographs (with Extension A and B-H) and the
	// compatibility block. Hanzi and kanji share these blocks, so a range
	// alone cannot tell Chinese from Japanese: see lint/charset.go.
	CJKIdeographs = Ranges{
		{0x3400, 0x4DBF},
		{0x4E00, 0x9FFF},
		{0xF900, 0xFAFF},
		{0x20000, 0x3134F},
	}

	Hiragana = Ranges{
		{0x3040, 0x309F},
	}

	// Katakana, Katakana Phonetic Extensions and half-width katakana.
	Katakana = Ranges{
		{0x30A0, 0x30FF},
		{0x31F0, 0x31FF},
		{0xFF66, 0xFF9F},
	}

	// Latin letters considered by the kana_mix check: ASCII letters plus the
	// letters of Latin-1 Supplement and Latin Extended-A/B.
	Latin = Ranges{
		{'A', 'Z'},
		{'a', 'z'},
		{0x00C0, 0x00D6},
		{0x00D8, 0x00F6},
		{0x00F8, 0x024F},
	}

	// Invisible or format characters that should not appear in ordinary
	// Japanese prose. Control characters other than TAB/LF/CR are checked
	// separately.
	Invisible = Ranges{
		{0x00AD, 0x00AD}, // SOFT HYPHEN
		{0x034F, 0x034F}, // COMBINING GRAPHEME JOINER
		{0x061C, 0x061C}, // ARABIC LETTER MARK
		{0x115F, 0x1160}, // HANGUL CHOSEONG/JUNGSEONG FILLER
		{0x180E, 0x180E}, // MONGOLIAN VOWEL SEPARATOR
		{0x200B, 0x200F}, // ZWSP, ZWNJ, ZWJ, LRM, RLM
		{0x202A, 0x202E}, // bidi embedding / override
		{0x2060, 0x2064}, // WORD JOINER, invisible operators
		{0x2066, 0x2069}, // bidi isolates
		{0x3164, 0x3164}, // HANGUL FILLER
		{0xFEFF, 0xFEFF}, // ZERO WIDTH NO-BREAK SPACE / BOM
		{0xFFA0, 0xFFA0}, // HALFWIDTH HANGUL FILLER
		{0xFFF9, 0xFFFB}, // interlinear annotation
		{0xFFFD, 0xFFFD}, // REPLACEMENT CHARACTER (mojibake marker)
	}
)

// ScriptRanges maps an issue type to the ranges that drive its detection.
// It is exposed by GET /dict and by the MCP get_dict tool.
//
// simplified_chinese and traditional_chinese share the CJK blocks with
// Japanese kanji; the table lists the blocks that are inspected, and the
// actual decision is made by dictionary lookup and charset membership.
func ScriptRanges() map[string]string {
	return map[string]string{
		"simplified_chinese":  CJKIdeographs.String(),
		"traditional_chinese": CJKIdeographs.String(),
		"korean":              Korean.String(),
		"cyrillic":            Cyrillic.String(),
		"full_width_alnum":    FullWidthAlnum.String(),
		"invisible":           Invisible.String() + ", C0/C1 controls except TAB, LF, CR",
		"kana_mix":            Latin.String(),
		"hiragana":            Hiragana.String(),
		"katakana":            Katakana.String(),
	}
}
