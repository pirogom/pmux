package termlib

// runeWidth returns the number of terminal columns rune r occupies.
//
// It returns 0 for control characters and combining marks (which must not
// advance the cursor), 2 for East Asian Wide / Fullwidth code points (CJK,
// Hangul syllables, most emoji), and 1 otherwise.
//
// This is a self-contained approximation of github.com/mattn/go-runewidth
// covering the ranges that matter for a development terminal (Latin, CJK,
// Hangul, Kana, emoji). It intentionally avoids pulling in a dependency; the
// model is a shadow state, so rare exotic-range imprecision is acceptable.
func runeWidth(r rune) int {
	if r == 0 {
		return 0
	}
	// C0/C1 control characters and DEL.
	if r < 0x20 || (r >= 0x7F && r < 0xA0) {
		return 0
	}
	if isZeroWidth(r) {
		return 0
	}
	if isWide(r) {
		return 2
	}
	return 1
}

// isZeroWidth reports whether r is a combining mark or other zero-advance code
// point (combining diacritics, variation selectors, ZWJ, format characters).
func isZeroWidth(r rune) bool {
	switch {
	case r >= 0x0300 && r <= 0x036F, // Combining Diacritical Marks
		r >= 0x0483 && r <= 0x0489,
		r >= 0x0591 && r <= 0x05BD,
		r >= 0x0610 && r <= 0x061A,
		r >= 0x064B && r <= 0x065F,
		r >= 0x0670 && r <= 0x0670,
		r >= 0x06D6 && r <= 0x06DC,
		r >= 0x0730 && r <= 0x074A,
		r >= 0x1AB0 && r <= 0x1AFF,
		r >= 0x1DC0 && r <= 0x1DFF,
		r >= 0x200B && r <= 0x200F, // ZWSP, ZWNJ, ZWJ, LRM, RLM
		r >= 0x20D0 && r <= 0x20FF,
		r >= 0xFE00 && r <= 0xFE0F, // Variation Selectors
		r >= 0xFE20 && r <= 0xFE2F,
		r >= 0xE0100 && r <= 0xE01EF:
		return true
	}
	return false
}

// isWide reports whether r is an East Asian Wide (W) or Fullwidth (F) code
// point per Unicode East Asian Width, using the common contiguous ranges.
func isWide(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // Hangul Jamo initial/medial
		r >= 0x2329 && r <= 0x232A,
		r >= 0x2E80 && r <= 0x303E, // CJK Radicals Supplement .. CJK Symbols
		r >= 0x3041 && r <= 0x33FF, // Hiragana .. CJK Compatibility
		r >= 0x3400 && r <= 0x4DBF, // CJK Unified Ideographs Extension A
		r >= 0x4E00 && r <= 0x9FFF, // CJK Unified Ideographs
		r >= 0xA000 && r <= 0xA4CF, // Yi Syllables/Radicals
		r >= 0xA960 && r <= 0xA97F, // Hangul Jamo Extended-A
		r >= 0xAC00 && r <= 0xD7A3, // Hangul Syllables
		r >= 0xF900 && r <= 0xFAFF, // CJK Compatibility Ideographs
		r >= 0xFE10 && r <= 0xFE19,
		r >= 0xFE30 && r <= 0xFE52,
		r >= 0xFE54 && r <= 0xFE66,
		r >= 0xFE68 && r <= 0xFE6B,
		r >= 0xFF00 && r <= 0xFF60, // Fullwidth Forms
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x16FE0 && r <= 0x16FE4,
		r >= 0x17000 && r <= 0x18AFF, // Tangut etc.
		r >= 0x1B000 && r <= 0x1B12F,
		r >= 0x1F004 && r <= 0x1F004,
		r >= 0x1F0CF && r <= 0x1F0CF,
		r >= 0x1F18E && r <= 0x1F18E,
		r >= 0x1F191 && r <= 0x1F19A,
		r >= 0x1F200 && r <= 0x1F320,
		r >= 0x1F32D && r <= 0x1F335,
		r >= 0x1F337 && r <= 0x1F37C,
		r >= 0x1F37E && r <= 0x1F393,
		r >= 0x1F3A0 && r <= 0x1F3CA,
		r >= 0x1F3CF && r <= 0x1F3D3,
		r >= 0x1F3E0 && r <= 0x1F3F0,
		r >= 0x1F3F4 && r <= 0x1F3F4,
		r >= 0x1F3F8 && r <= 0x1F43E,
		r >= 0x1F440 && r <= 0x1F440,
		r >= 0x1F442 && r <= 0x1F4FC,
		r >= 0x1F4FF && r <= 0x1F53D,
		r >= 0x1F54B && r <= 0x1F54E,
		r >= 0x1F550 && r <= 0x1F567,
		r >= 0x1F57A && r <= 0x1F57A,
		r >= 0x1F595 && r <= 0x1F596,
		r >= 0x1F5A4 && r <= 0x1F5A4,
		r >= 0x1F5FB && r <= 0x1F64F,
		r >= 0x1F680 && r <= 0x1F6C5,
		r >= 0x1F6CC && r <= 0x1F6CC,
		r >= 0x1F6D0 && r <= 0x1F6D2,
		r >= 0x1F6EB && r <= 0x1F6EC,
		r >= 0x1F6F4 && r <= 0x1F6FC,
		r >= 0x1F7E0 && r <= 0x1F7EB,
		r >= 0x1F90C && r <= 0x1F93A,
		r >= 0x1F93C && r <= 0x1F945,
		r >= 0x1F947 && r <= 0x1F978,
		r >= 0x1F97A && r <= 0x1F9CB,
		r >= 0x1F9CD && r <= 0x1F9FF,
		r >= 0x1FA70 && r <= 0x1FA74,
		r >= 0x1FA78 && r <= 0x1FA7A,
		r >= 0x1FA80 && r <= 0x1FA86,
		r >= 0x1FA90 && r <= 0x1FAA8,
		r >= 0x1FAB0 && r <= 0x1FAB6,
		r >= 0x1FAC0 && r <= 0x1FAC2,
		r >= 0x1FAD0 && r <= 0x1FAD6,
		r >= 0x20000 && r <= 0x2FFFD, // CJK Extension B+
		r >= 0x30000 && r <= 0x3FFFD:
		return true
	}
	return false
}
