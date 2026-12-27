package lint

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sh-sunfaded/go-text-lint/dictionaries"
)

// Entry is one dictionary mapping: Term is reported as an issue of Type and
// replaced by Correct. An empty Correct marks a term for review only.
type Entry struct {
	Term       string    `json:"term"`
	Correct    string    `json:"correct"`
	Type       IssueType `json:"type"`
	Confidence float64   `json:"confidence"`
	Builtin    bool      `json:"builtin"`
}

// String formats the entry as in SPEC.md's GET /dict ("选→選").
func (e Entry) String() string { return e.Term + "→" + e.Correct }

// Line formats the entry as a table file line.
func (e Entry) Line() string { return e.Term + "→" + e.Correct + "\t" + string(e.Type) }

const (
	maxTermRunes    = 64
	maxCorrectRunes = 256
)

// SIMPTable is the correction dictionary (the "SIMP表"). Despite the name it
// holds entries of any issue type; the built-in tables cover simplified and
// traditional Chinese, and users can add their own terms at run time. It is
// safe for concurrent use.
type SIMPTable struct {
	mu         sync.RWMutex
	mappings   map[string]Entry
	firstRunes map[rune]struct{}
	maxRunes   int
}

// NewSIMPTable returns an empty table.
func NewSIMPTable() *SIMPTable {
	return &SIMPTable{mappings: map[string]Entry{}, firstRunes: map[rune]struct{}{}}
}

// LoadDefaultTables returns a table holding the embedded simplified and
// traditional Chinese tables.
func LoadDefaultTables() (*SIMPTable, error) {
	s := NewSIMPTable()
	if err := s.LoadString("simp_table.txt", dictionaries.SimpTable, SimplifiedChinese, true); err != nil {
		return nil, err
	}
	if err := s.LoadString("trad_table.txt", dictionaries.TradTable, TraditionalChinese, true); err != nil {
		return nil, err
	}
	return s, nil
}

// Load reads a table file from path. Its entries default to
// simplified_chinese and are treated as built-in (their confidence is lowered
// when the term is also a common Japanese kanji).
func (s *SIMPTable) Load(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return s.LoadString(path, string(data), SimplifiedChinese, true)
}

// LoadUserFile reads terms previously saved with Add (see Entry.Line). A
// missing file is not an error.
func (s *SIMPTable) LoadUserFile(path string) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.LoadString(path, string(data), SimplifiedChinese, false)
}

// LoadString parses table data. name is used in error messages.
func (s *SIMPTable) LoadString(name, data string, defaultType IssueType, builtin bool) error {
	sc := bufio.NewScanner(strings.NewReader(data))
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		term, correct, typ, err := parseLine(line, defaultType)
		if err != nil {
			return fmt.Errorf("%s:%d: %w", name, lineNo, err)
		}
		if _, err := s.add(term, correct, typ, builtin); err != nil {
			return fmt.Errorf("%s:%d: %w", name, lineNo, err)
		}
	}
	return sc.Err()
}

func parseLine(line string, defaultType IssueType) (term, correct string, typ IssueType, err error) {
	typ = defaultType
	if i := strings.IndexByte(line, '\t'); i >= 0 {
		t, perr := ParseIssueType(strings.TrimSpace(line[i+1:]))
		if perr != nil {
			return "", "", "", perr
		}
		typ = t
		line = strings.TrimSpace(line[:i])
	}
	sep := "→"
	i := strings.Index(line, sep)
	if i < 0 {
		sep = "->"
		i = strings.Index(line, sep)
	}
	if i < 0 {
		return "", "", "", fmt.Errorf("missing '→' in %q", line)
	}
	return strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+len(sep):]), typ, nil
}

// Add inserts or replaces a user term and returns the stored entry.
func (s *SIMPTable) Add(term, correct string, t IssueType) (Entry, error) {
	return s.add(term, correct, t, false)
}

func (s *SIMPTable) add(term, correct string, t IssueType, builtin bool) (Entry, error) {
	term, correct = strings.TrimSpace(term), strings.TrimSpace(correct)
	switch {
	case term == "":
		return Entry{}, fmt.Errorf("term is empty")
	case !utf8.ValidString(term) || !utf8.ValidString(correct):
		return Entry{}, fmt.Errorf("term and correct must be valid UTF-8")
	case utf8.RuneCountInString(term) > maxTermRunes:
		return Entry{}, fmt.Errorf("term is longer than %d characters", maxTermRunes)
	case utf8.RuneCountInString(correct) > maxCorrectRunes:
		return Entry{}, fmt.Errorf("correct is longer than %d characters", maxCorrectRunes)
	case strings.ContainsAny(term+correct, "\t\r\n"):
		return Entry{}, fmt.Errorf("term and correct must not contain tabs or line breaks")
	case term == correct:
		return Entry{}, fmt.Errorf("term and correct are the same")
	}
	if _, err := ParseIssueType(string(t)); err != nil {
		return Entry{}, err
	}

	e := Entry{Term: term, Correct: correct, Type: t, Confidence: 1.0, Builtin: builtin}
	if builtin {
		if r, size := utf8.DecodeRuneInString(term); size == len(term) && IsJapaneseKanji(r) {
			// Also an ordinary Japanese kanji (个, 斗, 冲 ...): likely, not certain.
			e.Confidence = 0.6
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.mappings[term] = e
	first, _ := utf8.DecodeRuneInString(term)
	s.firstRunes[first] = struct{}{}
	if n := utf8.RuneCountInString(term); n > s.maxRunes {
		s.maxRunes = n
	}
	return e, nil
}

// Lookup returns the entry for term.
func (s *SIMPTable) Lookup(term string) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.mappings[term]
	return e, ok
}

// Len returns the number of entries.
func (s *SIMPTable) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.mappings)
}

// Entries returns all entries sorted by type, then term.
func (s *SIMPTable) Entries() []Entry {
	s.mu.RLock()
	out := make([]Entry, 0, len(s.mappings))
	for _, e := range s.mappings {
		out = append(out, e)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Term < out[j].Term
	})
	return out
}

// Check reports every dictionary term found in text, longest match first.
func (s *SIMPTable) Check(text string) []Issue {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var issues []Issue
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if _, ok := s.firstRunes[r]; !ok {
			i += size
			continue
		}
		// Collect the byte ends of up to maxRunes runes starting at i.
		ends := make([]int, 0, s.maxRunes)
		for j, n := i, 0; j < len(text) && n < s.maxRunes; n++ {
			_, sz := utf8.DecodeRuneInString(text[j:])
			j += sz
			ends = append(ends, j)
		}
		matched := false
		for k := len(ends) - 1; k >= 0; k-- {
			e, ok := s.mappings[text[i:ends[k]]]
			if !ok {
				continue
			}
			is := Issue{
				Type:       e.Type,
				Original:   e.Term,
				Suggested:  e.Correct,
				Confidence: e.Confidence,
				Action:     ActionReplace,
				Source:     SourceDictionary,
				Message:    "辞書: " + e.String(),
				Start:      i,
				End:        ends[k],
			}
			switch {
			case e.Correct == "":
				is.Action = ActionReview
				is.Message = "辞書: 要確認の語"
			case e.Confidence < ReplaceThreshold:
				is.Action = ActionReview
				is.Message = "辞書: " + e.String() + "（日本語でも使われる字のため要確認）"
			}
			issues = append(issues, is)
			i = ends[k]
			matched = true
			break
		}
		if !matched {
			i += size
		}
	}
	return issues
}
