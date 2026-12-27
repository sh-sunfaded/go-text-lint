package lint

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/sh-sunfaded/go-text-lint/dictionaries"
)

func newTestLinter(t *testing.T) *Linter {
	t.Helper()
	table, err := LoadDefaultTables()
	if err != nil {
		t.Fatalf("LoadDefaultTables: %v", err)
	}
	return New(table)
}

func TestSpecExample(t *testing.T) {
	l := newTestLinter(t)
	res := l.Inspect("この文字は选です", Options{})
	if len(res.Issues) != 1 {
		t.Fatalf("want 1 issue, got %+v", res.Issues)
	}
	is := res.Issues[0]
	if is.Type != SimplifiedChinese || is.Original != "选" || is.Suggested != "選" || is.Confidence != 1.0 {
		t.Errorf("unexpected issue %+v", is)
	}
	if is.Position != 5 || is.Line != 1 || is.Column != 6 || is.Length != 1 {
		t.Errorf("position: got pos=%d line=%d col=%d len=%d", is.Position, is.Line, is.Column, is.Length)
	}
	if res.Corrected != "この文字は選です" {
		t.Errorf("corrected = %q", res.Corrected)
	}
}

// TestAllSevenTypes is the Phase 1 completion check: every issue type of
// SPEC.md's 検査項目 is detected.
func TestAllSevenTypes(t *testing.T) {
	l := newTestLinter(t)
	cases := []struct {
		name      string
		text      string
		typ       IssueType
		original  string
		suggested string
		action    Action
		corrected string
	}{
		{"simplified dictionary", "这是问题", SimplifiedChinese, "这", "這", ActionReplace, "這是問題"},
		{"simplified charset only", "そうです吗？", SimplifiedChinese, "吗", "", ActionReview, ""},
		{"traditional dictionary", "日本語で說明する", TraditionalChinese, "說", "説", ActionReplace, "日本語で説明する"},
		{"traditional charset only", "這種東西嗎", TraditionalChinese, "嗎", "", ActionReview, ""},
		{"korean", "今日は안녕하세요です", Korean, "안녕하세요", "", ActionReview, "今日は안녕하세요です"},
		{"cyrillic", "これはПриветです", Cyrillic, "Привет", "", ActionReview, "これはПриветです"},
		{"full width alnum", "型番はＡＢＣ１２３です", FullWidthAlnum, "ＡＢＣ１２３", "ABC123", ActionReplace, "型番はABC123です"},
		{"invisible zwsp", "ゼロ\u200B幅", Invisible, "\u200B", "", ActionDelete, "ゼロ幅"},
		{"invisible bom", "\uFEFFタイトル", Invisible, "\uFEFF", "", ActionDelete, "タイトル"},
		{"invisible replacement char", "文字化け\uFFFDです", Invisible, "\uFFFD", "", ActionReview, "文字化け\uFFFDです"},
		{"invisible control", "改行\x07です", Invisible, "\x07", "", ActionDelete, "改行です"},
		{"kana mix", "これはtestです", KanaMix, "test", "", ActionReview, "これはtestです"},
		{"kana mix accented", "それはcaféです", KanaMix, "café", "", ActionReview, "それはcaféです"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := l.Inspect(c.text, Options{})
			var found *Issue
			for i := range res.Issues {
				if res.Issues[i].Type == c.typ && res.Issues[i].Original == c.original {
					found = &res.Issues[i]
				}
			}
			if found == nil {
				t.Fatalf("no %s issue for %q in %+v", c.typ, c.original, res.Issues)
			}
			if found.Action != c.action {
				t.Errorf("action = %s, want %s", found.Action, c.action)
			}
			if c.suggested != "" && found.Suggested != c.suggested {
				t.Errorf("suggested = %q, want %q", found.Suggested, c.suggested)
			}
			if c.corrected != "" && res.Corrected != c.corrected {
				t.Errorf("corrected = %q, want %q", res.Corrected, c.corrected)
			}
		})
	}
}

func TestCleanJapaneseHasNoIssues(t *testing.T) {
	l := newTestLinter(t)
	texts := []string{
		"吾輩は猫である。名前はまだ無い。",
		"机の上に本があります。後で読みます。",
		"東京都千代田区で会議を開催し、APIの設計を議論した。",
		"Goで書いたHTTPサーバーをCloud Runにデプロイする。",
		"渡邉さんと髙橋さんは﨑山へ行った。",
		"剝がす、𠮟る、頰、塡める",
		"今日は 2026年12月27日 です。",
		"家族👨‍👩‍👧で出かけた。",
		"中国語の「个」ではなく「個」を使う。", // 个 is JIS: low confidence only
	}
	for _, text := range texts {
		res := l.Inspect(text, Options{MinConfidence: 0.7})
		if len(res.Issues) != 0 {
			t.Errorf("%q: unexpected issues %+v", text, res.Issues)
		}
		if res.Corrected != text {
			t.Errorf("%q: corrected changed to %q", text, res.Corrected)
		}
	}
}

func TestMergeAdjacentChinese(t *testing.T) {
	l := newTestLinter(t)
	res := l.Inspect("这个问题很重要", Options{})
	if len(res.Issues) == 0 {
		t.Fatal("no issues")
	}
	first := res.Issues[0]
	if first.Original != "这个问题" || first.Suggested != "這個問題" || first.Action != ActionReplace {
		t.Errorf("merged issue = %+v", first)
	}
	if first.Confidence != 0.9 { // mean of 1, 0.6 (个 is also a JIS kanji), 1, 1
		t.Errorf("confidence = %v, want 0.9", first.Confidence)
	}
	if !strings.HasPrefix(res.Corrected, "這個問題") {
		t.Errorf("corrected = %q", res.Corrected)
	}
}

func TestAmbiguousKanjiAloneIsOnlyReviewed(t *testing.T) {
	l := newTestLinter(t)
	for _, text := range []string{"渡邊さんに連絡する", "个人"} {
		res := l.Inspect(text, Options{})
		if len(res.Issues) != 1 || res.Issues[0].Action != ActionReview || res.Issues[0].Suggested == "" {
			t.Errorf("%q: issues = %+v", text, res.Issues)
		}
		if res.Corrected != text {
			t.Errorf("%q: corrected = %q, want unchanged", text, res.Corrected)
		}
	}
}

func TestMergeWithUnknownCharBecomesReview(t *testing.T) {
	l := newTestLinter(t)
	res := l.Inspect("选吗", Options{})
	if len(res.Issues) != 1 {
		t.Fatalf("issues = %+v", res.Issues)
	}
	is := res.Issues[0]
	if is.Action != ActionReview || is.Suggested != "選吗" {
		t.Errorf("issue = %+v", is)
	}
	if res.Corrected != "选吗" {
		t.Errorf("review issue must not change the text, got %q", res.Corrected)
	}
}

func TestOverlapPriority(t *testing.T) {
	table := NewSIMPTable()
	if _, err := table.Add("Emerald", "エメラルド", KanaMix); err != nil {
		t.Fatal(err)
	}
	if _, err := table.Add("emerald", "エメラルド", KanaMix); err != nil {
		t.Fatal(err)
	}
	l := New(table)
	res := l.Inspect("宝石のemeraldが光る", Options{})
	if len(res.Issues) != 1 || res.Issues[0].Source != SourceDictionary {
		t.Fatalf("dictionary issue should win, got %+v", res.Issues)
	}
	if res.Corrected != "宝石のエメラルドが光る" {
		t.Errorf("corrected = %q", res.Corrected)
	}
}

func TestKanaMixHeuristics(t *testing.T) {
	l := newTestLinter(t)
	for text, want := range map[string]int{
		"これはtestです":       1,
		"APIを使う":          0, // starts the text
		"このAPIを使う":        0, // upper case: deliberate
		"約3kmです":          0, // digit before
		"これは test です":     0, // spaced
		"Goのgoroutineを使う": 1,
	} {
		res := l.Inspect(text, Options{Types: []IssueType{KanaMix}})
		if len(res.Issues) != want {
			t.Errorf("%q: got %d issues %+v, want %d", text, len(res.Issues), res.Issues, want)
		}
	}
}

func TestOptions(t *testing.T) {
	l := newTestLinter(t)
	text := "これはtestで、选です"
	if got := len(l.Inspect(text, Options{}).Issues); got != 2 {
		t.Fatalf("got %d issues, want 2", got)
	}
	if got := l.Inspect(text, Options{MinConfidence: 0.5}).Issues; len(got) != 1 || got[0].Type != SimplifiedChinese {
		t.Errorf("min confidence: %+v", got)
	}
	if got := l.Inspect(text, Options{Types: []IssueType{KanaMix}}).Issues; len(got) != 1 || got[0].Type != KanaMix {
		t.Errorf("types filter: %+v", got)
	}
	res := l.Inspect(text, Options{Types: []IssueType{KanaMix}})
	if res.Corrected != text {
		t.Errorf("filtered-out fixes must not be applied: %q", res.Corrected)
	}
}

func TestLineAndColumn(t *testing.T) {
	l := newTestLinter(t)
	res := l.Inspect("一行目\n二行目の选\n", Options{})
	if len(res.Issues) != 1 {
		t.Fatalf("issues = %+v", res.Issues)
	}
	is := res.Issues[0]
	if is.Line != 2 || is.Column != 5 || is.Position != 8 {
		t.Errorf("got line=%d col=%d pos=%d", is.Line, is.Column, is.Position)
	}
}

func TestInvalidUTF8(t *testing.T) {
	l := newTestLinter(t)
	text := "壊れた\xe3\x81文字"
	res := l.Inspect(text, Options{})
	if len(res.Issues) != 2 {
		t.Fatalf("issues = %+v", res.Issues)
	}
	for _, is := range res.Issues {
		if is.Type != Invisible || is.Action != ActionReview {
			t.Errorf("issue = %+v", is)
		}
	}
	if !utf8.ValidString(res.Corrected) {
		t.Errorf("corrected text is not valid UTF-8: %q", res.Corrected)
	}
}

func TestZWJOutsideEmojiIsFlagged(t *testing.T) {
	res := DetectInvisible("日本\u200D語")
	if len(res) != 1 || res[0].Action != ActionDelete {
		t.Errorf("got %+v", res)
	}
}

func TestHangulFillerIsInvisibleNotKorean(t *testing.T) {
	l := newTestLinter(t)
	res := l.Inspect("名前\u3164です", Options{})
	if len(res.Issues) != 1 || res.Issues[0].Type != Invisible {
		t.Errorf("got %+v", res.Issues)
	}
}

func TestTableAddAndUserFile(t *testing.T) {
	table := NewSIMPTable()
	if _, err := table.Add("", "x", SimplifiedChinese); err == nil {
		t.Error("empty term accepted")
	}
	if _, err := table.Add("a\tb", "x", SimplifiedChinese); err == nil {
		t.Error("tab accepted")
	}
	if _, err := table.Add("x", "y", "bogus"); err == nil {
		t.Error("unknown type accepted")
	}
	if _, err := table.Add("same", "same", KanaMix); err == nil {
		t.Error("identical term and correct accepted")
	}
	e, err := table.Add("禁止語", "", KanaMix)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "user_dict.txt")
	if err := os.WriteFile(path, []byte(e.Line()+"\n选→選\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := NewSIMPTable()
	if err := loaded.LoadUserFile(path); err != nil {
		t.Fatal(err)
	}
	if got, ok := loaded.Lookup("禁止語"); !ok || got.Type != KanaMix || got.Correct != "" || got.Builtin {
		t.Errorf("lookup = %+v %v", got, ok)
	}
	if err := loaded.LoadUserFile(filepath.Join(t.TempDir(), "missing.txt")); err != nil {
		t.Errorf("missing user file: %v", err)
	}

	res := New(loaded).Inspect("これは禁止語です", Options{})
	if len(res.Issues) != 1 || res.Issues[0].Action != ActionReview {
		t.Errorf("review-only term: %+v", res.Issues)
	}
}

func TestParseLineFormats(t *testing.T) {
	table := NewSIMPTable()
	data := "# comment\n\n选→選\n这->這\n Emerald→エメラルド\tkana_mix\n"
	if err := table.LoadString("test", data, SimplifiedChinese, false); err != nil {
		t.Fatal(err)
	}
	if table.Len() != 3 {
		t.Errorf("len = %d", table.Len())
	}
	if e, _ := table.Lookup("Emerald"); e.Type != KanaMix || e.Correct != "エメラルド" {
		t.Errorf("Emerald = %+v", e)
	}
	if err := table.LoadString("bad", "no separator\n", SimplifiedChinese, false); err == nil {
		t.Error("line without separator accepted")
	}
}

func TestConcurrentCheckAndAdd(t *testing.T) {
	l := newTestLinter(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			l.Inspect("この文字は选です", Options{})
		}()
		go func(i int) {
			defer wg.Done()
			_, _ = l.Table().Add(string(rune('a'+i))+"語", "x", KanaMix)
		}(i)
	}
	wg.Wait()
}

// TestBuiltinTables checks the embedded tables themselves: every suggestion
// must be a kanji usable in Japanese, every term must differ from it, and no
// term may be listed twice.
func TestBuiltinTables(t *testing.T) {
	for name, data := range map[string]string{
		"simp_table.txt": dictionaries.SimpTable,
		"trad_table.txt": dictionaries.TradTable,
	} {
		seen := map[string]bool{}
		for i, line := range strings.Split(data, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			term, correct, _, err := parseLine(line, SimplifiedChinese)
			if err != nil {
				t.Errorf("%s:%d: %v", name, i+1, err)
				continue
			}
			if seen[term] {
				t.Errorf("%s:%d: duplicate term %q", name, i+1, term)
			}
			seen[term] = true
			if term == correct {
				t.Errorf("%s:%d: term equals correct %q", name, i+1, term)
			}
			for _, r := range correct {
				if !IsJapaneseKanji(r) {
					t.Errorf("%s:%d: suggestion %q is not a common Japanese kanji", name, i+1, correct)
				}
			}
		}
	}
}

func TestApplySkipsOverlaps(t *testing.T) {
	text := "abcdef"
	got := Apply(text, []Issue{
		{Start: 1, End: 3, Action: ActionReplace, Suggested: "X"},
		{Start: 2, End: 4, Action: ActionReplace, Suggested: "Y"},
		{Start: 4, End: 5, Action: ActionDelete},
		{Start: 5, End: 6, Action: ActionReview, Suggested: "Z"},
	})
	if got != "aXdf" {
		t.Errorf("Apply = %q", got)
	}
}

func BenchmarkInspect(b *testing.B) {
	table, _ := LoadDefaultTables()
	l := New(table)
	text := strings.Repeat("この文字は选です。これはtestで、ＡＢＣと\u200Bが混ざっています。", 100)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Inspect(text, Options{})
	}
}
