package ai

import (
	"encoding/json"
	"fmt"
	"strings"
)

// The problematic part of a segment is wrapped in these brackets. They are
// rare in ordinary text, unlike 【】 or 「」.
const (
	MarkOpen  = "⟦"
	MarkClose = "⟧"
)

// Mark wraps the problematic part with its context.
func Mark(before, target, after string) string {
	return before + MarkOpen + target + MarkClose + after
}

// Unmark returns the marked part of a segment.
func Unmark(segment string) (string, error) {
	i := strings.Index(segment, MarkOpen)
	j := strings.LastIndex(segment, MarkClose)
	if i < 0 || j < i {
		return "", fmt.Errorf("segment has no %s...%s marker", MarkOpen, MarkClose)
	}
	return segment[i+len(MarkOpen) : j], nil
}

var issueHints = map[string]string{
	"simplified_chinese":  "簡体字が混入している可能性があります。日本語の漢字（新字体）や日本語の表現に直してください。",
	"traditional_chinese": "繁体字が混入している可能性があります。日本語の漢字（新字体）に直してください。人名・地名の旧字体ならそのままにしてください。",
	"korean":              "ハングルが混入しています。文脈に合う日本語に置き換えてください。",
	"cyrillic":            "キリル文字が混入しています。文脈に合う日本語またはラテン文字に置き換えてください。",
	"kana_mix":            "和文の中にラテン文字の語が挟まっています。日本語にすべき語なら日本語に、正しい用語ならそのままにしてください。",
	"full_width_alnum":    "全角英数字です。半角に直してください。",
	"invisible":           "不可視文字です。削除してください。",
}

const systemPrompt = `あなたは日本語テキストの校正アシスタントです。
入力の文の中で ⟦ と ⟧ で囲まれた部分だけを、文脈に合う自然な日本語に直してください。
囲みの外は変更しないでください。直す必要がなければ、囲みの中身をそのまま返してください。
出力は次の形式の JSON オブジェクト1つだけにしてください。説明文は不要です。
{"suggested": "囲みの部分を置き換える文字列", "confidence": 0.0から1.0の数値}`

// BuildPrompt returns the system and user prompts for one correction.
func BuildPrompt(segment, issueType string) (system, user string) {
	hint := issueHints[issueType]
	if hint == "" {
		hint = "文字の混入・破損の可能性があります。"
	}
	return systemPrompt, fmt.Sprintf("問題の種類: %s\n説明: %s\n文: %s", issueType, hint, segment)
}

// ParseCorrection reads the provider's reply. It tolerates code fences and
// text around the JSON object.
func ParseCorrection(reply, original string) (*Correction, error) {
	s := strings.TrimSpace(reply)
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return nil, fmt.Errorf("reply has no JSON object: %q", truncate(s, 120))
	}
	var raw struct {
		Suggested  *string  `json:"suggested"`
		Confidence *float64 `json:"confidence"`
	}
	if err := json.Unmarshal([]byte(s[i:j+1]), &raw); err != nil {
		return nil, fmt.Errorf("reply is not valid JSON: %w", err)
	}
	if raw.Suggested == nil {
		return nil, fmt.Errorf("reply has no \"suggested\" field")
	}
	suggested := strings.TrimSpace(*raw.Suggested)
	// Some models echo the markers back.
	suggested = strings.TrimSuffix(strings.TrimPrefix(suggested, MarkOpen), MarkClose)

	conf := 0.5
	if raw.Confidence != nil {
		conf = *raw.Confidence
	}
	if conf < 0 {
		conf = 0
	}
	if conf > 1 {
		conf = 1
	}
	return &Correction{Original: original, Suggested: suggested, Confidence: conf}, nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
