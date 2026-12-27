package lint

import (
	"fmt"
	"unicode"
	"unicode/utf8"

	"github.com/sh-sunfaded/go-text-lint/dictionaries"
)

// isInvisible reports whether r is an invisible/format character or a
// control character other than TAB, LF and CR.
func isInvisible(r rune) bool {
	if r == '\t' || r == '\n' || r == '\r' {
		return false
	}
	if r < 0x20 || r == 0x7F || (r >= 0x80 && r <= 0x9F) {
		return true
	}
	return dictionaries.Invisible.Contains(r)
}

// DetectInvisible reports invisible characters, U+FFFD replacement
// characters (the usual trace of mojibake) and bytes that are not valid
// UTF-8.
//
// Zero-width and format characters are deleted in the corrected text.
// U+FFFD and invalid bytes stand for text that is already lost, so they are
// only flagged for review.
func DetectInvisible(text string) []Issue {
	var issues []Issue
	var prev rune = -1
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		next, _ := utf8.DecodeRuneInString(text[i+size:])

		switch {
		case r == utf8.RuneError && size == 1:
			issues = append(issues, Issue{
				Type:       Invisible,
				Original:   text[i : i+1],
				Confidence: 1.0,
				Action:     ActionReview,
				Source:     SourceInvisible,
				Message:    fmt.Sprintf("不正なUTF-8バイト 0x%02X（文字化け）", text[i]),
				Start:      i,
				End:        i + 1,
			})
		case r == 0xFFFD:
			issues = append(issues, Issue{
				Type:       Invisible,
				Original:   text[i : i+size],
				Confidence: 1.0,
				Action:     ActionReview,
				Source:     SourceInvisible,
				Message:    "置換文字 U+FFFD（文字化けで元の文字が失われています）",
				Start:      i,
				End:        i + size,
			})
		case r == 0x200D && isEmojiPart(prev) && isEmojiPart(next):
			// ZERO WIDTH JOINER inside an emoji sequence (👨‍👩‍👧) is legitimate.
		case isInvisible(r):
			issues = append(issues, Issue{
				Type:       Invisible,
				Original:   text[i : i+size],
				Confidence: 0.95,
				Action:     ActionDelete,
				Source:     SourceInvisible,
				Message:    fmt.Sprintf("不可視文字 U+%04X（%s）", r, invisibleName(r)),
				Start:      i,
				End:        i + size,
			})
		}
		prev = r
		i += size
	}
	return issues
}

func isEmojiPart(r rune) bool {
	return r >= 0x1F000 || r == 0xFE0F || unicode.Is(unicode.So, r)
}

func invisibleName(r rune) string {
	switch {
	case r == 0x00AD:
		return "SOFT HYPHEN"
	case r == 0x200B:
		return "ZERO WIDTH SPACE"
	case r == 0x200C:
		return "ZERO WIDTH NON-JOINER"
	case r == 0x200D:
		return "ZERO WIDTH JOINER"
	case r == 0x200E || r == 0x200F || r == 0x061C:
		return "方向制御マーク"
	case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return "双方向テキスト制御"
	case r == 0x2060:
		return "WORD JOINER"
	case r == 0xFEFF:
		return "BOM / ZERO WIDTH NO-BREAK SPACE"
	case r == 0x3164 || r == 0xFFA0 || r == 0x115F || r == 0x1160:
		return "HANGUL FILLER"
	case r < 0x20 || r == 0x7F || (r >= 0x80 && r <= 0x9F):
		return "制御文字"
	}
	return "書式文字"
}
