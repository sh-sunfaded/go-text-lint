package lint

import (
	"sync"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"github.com/sh-sunfaded/go-text-lint/dictionaries"
)

// Hanzi and kanji share the CJK Unified Ideographs blocks, so a Unicode range
// alone cannot tell "选" (simplified Chinese) from "選" (Japanese). As a
// second signal after the dictionaries, the engine asks which legacy national
// character sets can encode a character:
//
//   - Shift_JIS (Windows-31J: JIS X 0208 + NEC/IBM extensions): kanji that are
//     in everyday Japanese use. These are never reported unless a dictionary
//     says so.
//   - GB2312 only: characters of simplified Chinese.
//   - Big5 only: characters of traditional Chinese.
const (
	csJIS uint8 = 1 << iota
	csGB2312
	csBig5
	csComputed
)

// joyo2010 lists Joyo kanji (2010 revision) that are outside JIS X 0208.
var joyo2010 = map[rune]bool{
	0x20B9F: true, // 𠮟
	0x525D:  true, // 剝
	0x5861:  true, // 塡
	0x9830:  true, // 頰
}

var (
	bmpOnce  sync.Once
	bmpClass [0x10000]uint8

	suppMu    sync.Mutex
	suppClass = map[rune]uint8{}
)

func encodable(e *encoding.Encoder, r rune) bool {
	_, err := e.String(string(r))
	return err == nil
}

func computeClass(sjis, gb, big5 *encoding.Encoder, r rune) uint8 {
	c := csComputed
	if encodable(sjis, r) || joyo2010[r] {
		c |= csJIS
	}
	if encodable(gb, r) {
		c |= csGB2312
	}
	if encodable(big5, r) {
		c |= csBig5
	}
	return c
}

func newEncoders() (sjis, gb, big5 *encoding.Encoder) {
	return japanese.ShiftJIS.NewEncoder(),
		simplifiedchinese.HZGB2312.NewEncoder(),
		traditionalchinese.Big5.NewEncoder()
}

func initBMP() {
	sjis, gb, big5 := newEncoders()
	for _, rg := range dictionaries.CJKIdeographs {
		for r := rg.Lo; r <= rg.Hi && r < 0x10000; r++ {
			bmpClass[r] = computeClass(sjis, gb, big5, r)
		}
	}
}

// charsetClass returns the charset membership bits of a CJK ideograph.
func charsetClass(r rune) uint8 {
	if r < 0x10000 {
		bmpOnce.Do(initBMP)
		if c := bmpClass[r]; c != 0 {
			return c
		}
		return csComputed
	}
	suppMu.Lock()
	defer suppMu.Unlock()
	if c, ok := suppClass[r]; ok {
		return c
	}
	sjis, gb, big5 := newEncoders()
	c := computeClass(sjis, gb, big5, r)
	suppClass[r] = c
	return c
}

// IsJapaneseKanji reports whether r is a kanji in common Japanese use
// (encodable in Shift_JIS/Windows-31J, or a 2010 Joyo addition).
func IsJapaneseKanji(r rune) bool {
	return dictionaries.CJKIdeographs.Contains(r) && charsetClass(r)&csJIS != 0
}

// classifyHanzi decides whether an ideograph that no dictionary knows looks
// like Chinese. ok is false for Japanese kanji and for characters that no
// signal points either way (rare kanji, names, JIS X 0213 characters).
func classifyHanzi(r rune) (t IssueType, confidence float64, ok bool) {
	c := charsetClass(r)
	if c&csJIS != 0 {
		return "", 0, false
	}
	gb, big5 := c&csGB2312 != 0, c&csBig5 != 0
	switch {
	case gb && !big5:
		return SimplifiedChinese, 0.7, true
	case big5 && !gb:
		return TraditionalChinese, 0.7, true
	case gb && big5:
		// Common to both Chinese standards but not to Japanese (啊, 咖, 么 ...).
		return SimplifiedChinese, 0.5, true
	}
	return "", 0, false
}
