package lint

// Linter runs every check over a text and builds the corrected version.
type Linter struct {
	detector *Detector
	table    *SIMPTable
}

// New returns a linter that uses table for dictionary lookups. A nil table
// is replaced by an empty one.
func New(table *SIMPTable) *Linter {
	if table == nil {
		table = NewSIMPTable()
	}
	return &Linter{detector: NewDetector(), table: table}
}

// Table returns the linter's dictionary.
func (l *Linter) Table() *SIMPTable { return l.table }

// Inspect checks text and returns the issues (sorted by position) and the
// text with every replace/delete issue applied.
func (l *Linter) Inspect(text string, opts Options) Result {
	var all []Issue
	all = append(all, DetectInvisible(text)...)
	all = append(all, l.table.Check(text)...)
	all = append(all, l.detector.DetectScript(text)...)

	issues := mergeAdjacent(text, resolveOverlaps(all))

	kept := issues[:0]
	for _, is := range issues {
		if opts.wants(is) {
			kept = append(kept, is)
		}
	}
	locate(text, kept)
	if kept == nil {
		kept = []Issue{}
	}
	return Result{Issues: kept, Corrected: Apply(text, kept)}
}
