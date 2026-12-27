package termlib

import (
	"strings"
	"testing"
)

// feed drives data through a parser bound to the screen.
func feed(s *Screen, data string) {
	p := NewParser(s)
	_, _ = p.Write([]byte(data))
}

// rowText returns the visible text of grid row y (blank cells as spaces,
// trailing spaces trimmed).
func rowText(s *Screen, y int) string {
	lines := s.active()
	row := (*lines)[y]
	var sb strings.Builder
	for x := 0; x < s.cols; x++ {
		r := row[x].R
		if r == 0 {
			r = ' '
		}
		sb.WriteRune(r)
	}
	return strings.TrimRight(sb.String(), " ")
}

func scrollbackText(s *Screen) []string {
	out := make([]string, 0, len(s.scrollback))
	for _, line := range s.scrollback {
		var sb strings.Builder
		for _, c := range line {
			r := c.R
			if r == 0 {
				r = ' '
			}
			sb.WriteRune(r)
		}
		out = append(out, strings.TrimRight(sb.String(), " "))
	}
	return out
}

func TestPlainText(t *testing.T) {
	s := NewScreen(20, 5)
	feed(s, "hello")
	if got := rowText(s, 0); got != "hello" {
		t.Errorf("row0 = %q, want %q", got, "hello")
	}
	if x, y := s.Cursor(); x != 5 || y != 0 {
		t.Errorf("cursor = (%d,%d), want (5,0)", x, y)
	}
}

func TestCarriageReturnLineFeed(t *testing.T) {
	s := NewScreen(20, 5)
	feed(s, "one\r\ntwo\r\n")
	if got := rowText(s, 0); got != "one" {
		t.Errorf("row0 = %q, want %q", got, "one")
	}
	if got := rowText(s, 1); got != "two" {
		t.Errorf("row1 = %q, want %q", got, "two")
	}
}

func TestCursorAddressing(t *testing.T) {
	s := NewScreen(20, 5)
	feed(s, "\x1b[3;5HX") // CUP row 3 col 5 (1-based)
	if x, y := s.Cursor(); x != 5 || y != 2 {
		t.Errorf("cursor after CUP = (%d,%d), want (5,2)", x, y)
	}
	if got := rowText(s, 2); !strings.Contains(got, "X") {
		t.Errorf("row2 = %q, want contains X", got)
	}
	// The X should be at column 5 (0-based index 4).
	lines := s.active()
	if (*lines)[2][4].R != 'X' {
		t.Errorf("cell (4,2) = %q, want 'X'", (*lines)[2][4].R)
	}
}

func TestRelativeCursorMovement(t *testing.T) {
	s := NewScreen(20, 5)
	feed(s, "\x1b[3;3H") // row3 col3 (1-based) -> (x=2, y=2)
	if x, y := s.Cursor(); x != 2 || y != 2 {
		t.Errorf("after CUP = (%d,%d), want (2,2)", x, y)
	}
	feed(s, "\x1b[A") // up -> (2,1)
	if x, y := s.Cursor(); x != 2 || y != 1 {
		t.Errorf("after up = (%d,%d), want (2,1)", x, y)
	}
	feed(s, "\x1b[B") // down -> (2,2)
	if x, y := s.Cursor(); x != 2 || y != 2 {
		t.Errorf("after down = (%d,%d), want (2,2)", x, y)
	}
	feed(s, "\x1b[2C") // right 2 -> (4,2)
	if x, _ := s.Cursor(); x != 4 {
		t.Errorf("after right2 x = %d, want 4", x)
	}
	feed(s, "\x1b[D") // left -> (3,2)
	if x, _ := s.Cursor(); x != 3 {
		t.Errorf("after left x = %d, want 3", x)
	}
}

func TestEraseLine(t *testing.T) {
	s := NewScreen(20, 3)
	feed(s, "abcdef")
	feed(s, "\r\x1b[1;3HX") // CR, CUP col3, write X -> "abXdef", cursor col index 3
	feed(s, "\x1b[0K")      // EL 0: erase cursor..end -> "abX"
	if got := rowText(s, 0); got != "abX" {
		t.Errorf("row0 = %q, want %q", got, "abX")
	}
}

func TestEraseDisplay(t *testing.T) {
	s := NewScreen(10, 3)
	feed(s, "aaa\r\nbbb\r\nccc")
	feed(s, "\x1b[2J") // clear whole screen
	for y := 0; y < 3; y++ {
		if got := rowText(s, y); got != "" {
			t.Errorf("row%d after ED2 = %q, want empty", y, got)
		}
	}
}

func TestSGRColors(t *testing.T) {
	s := NewScreen(10, 2)
	feed(s, "\x1b[31mR\x1b[0m")
	lines := s.active()
	cell := (*lines)[0][0]
	if cell.FG != 1 {
		t.Errorf("fg = %d, want 1 (red)", cell.FG)
	}
	feed(s, "\r\n\x1b[38;2;10;20;30mT")
	cell = (*lines)[1][0]
	want := packTrueColor(10, 20, 30)
	if cell.FG != want {
		t.Errorf("truecolor fg = %d, want %d", cell.FG, want)
	}
}

func TestAlternateBuffer(t *testing.T) {
	s := NewScreen(20, 3)
	feed(s, "main buffer")
	if s.AltBuffer() {
		t.Error("should start in main buffer")
	}
	feed(s, "\x1b[?1049h")
	if !s.AltBuffer() {
		t.Error("should be in alt buffer after ?1049h")
	}
	feed(s, "alt content")
	if got := rowText(s, 0); got != "alt content" {
		t.Errorf("alt row0 = %q", got)
	}
	feed(s, "\x1b[?1049l")
	if s.AltBuffer() {
		t.Error("should be back in main buffer after ?1049l")
	}
	if got := rowText(s, 0); got != "main buffer" {
		t.Errorf("main row0 restored = %q, want %q", got, "main buffer")
	}
}

func TestScrollback(t *testing.T) {
	s := NewScreen(10, 2)
	// No trailing newline on the last line to avoid the extra scroll.
	feed(s, "aaa\r\nbbb\r\nccc")
	sb := scrollbackText(s)
	if len(sb) == 0 {
		t.Fatal("expected scrollback to be populated")
	}
	if sb[0] != "aaa" {
		t.Errorf("scrollback[0] = %q, want %q", sb[0], "aaa")
	}
	// Visible screen should hold the most recent lines.
	if got := rowText(s, s.rows-1); got != "ccc" {
		t.Errorf("bottom row = %q, want %q", got, "ccc")
	}
}

func TestScrollShiftsRowsUp(t *testing.T) {
	// Regression: scrollUp must shift the remaining rows up (not just blank the
	// top row) so the visible screen stays coherent as content scrolls.
	s := NewScreen(10, 3)
	feed(s, "A\r\nB\r\nC\r\nD") // A,B,C fill screen; D triggers a scroll
	// After D scrolls A out: screen should show B, C, D.
	if got := rowText(s, 0); got != "B" {
		t.Errorf("row0 = %q, want %q", got, "B")
	}
	if got := rowText(s, 1); got != "C" {
		t.Errorf("row1 = %q, want %q", got, "C")
	}
	if got := rowText(s, 2); got != "D" {
		t.Errorf("row2 = %q, want %q", got, "D")
	}
	sb := scrollbackText(s)
	if len(sb) == 0 || sb[0] != "A" {
		t.Errorf("scrollback = %v, want [A]", sb)
	}
}

func TestScrollRegion(t *testing.T) {
	s := NewScreen(10, 4)
	feed(s, "L0\r\nL1\r\nL2\r\nL3") // fill all four rows
	feed(s, "\x1b[2;3r")            // scroll region rows 2-3 (1-based) = [1,2]
	feed(s, "\x1b[3;1H")            // cursor to region bottom (row index 2)
	feed(s, "\n")                   // LF at region bottom scrolls only the region
	// Rows outside the region (0 and 3) must be untouched.
	if got := rowText(s, 0); got != "L0" {
		t.Errorf("row0 = %q, want %q (outside region, unchanged)", got, "L0")
	}
	if got := rowText(s, 3); got != "L3" {
		t.Errorf("row3 = %q, want %q (outside region, unchanged)", got, "L3")
	}
	// Inside the region, L1 scrolled out and L2 moved up.
	if got := rowText(s, 1); got != "L2" {
		t.Errorf("row1 = %q, want %q (region scrolled)", got, "L2")
	}
}

func TestWideCharsKorean(t *testing.T) {
	s := NewScreen(20, 3)
	feed(s, "한글")
	lines := s.active()
	row := (*lines)[0]
	if row[0].R != '한' {
		t.Errorf("cell0 = %q, want '한'", row[0].R)
	}
	// Continuation cell must be blank.
	if row[1].R != 0 {
		t.Errorf("continuation cell = %q, want blank", row[1].R)
	}
	if row[2].R != '글' {
		t.Errorf("cell2 = %q, want '글'", row[2].R)
	}
	if x, _ := s.Cursor(); x != 4 {
		t.Errorf("cursor x = %d, want 4 (2 wide chars)", x)
	}
}

func TestUTF8SplitAcrossWrites(t *testing.T) {
	s := NewScreen(20, 3)
	p := NewParser(s)
	// "한" is 3 UTF-8 bytes; feed them one at a time.
	han := []byte("한")
	for _, b := range han {
		_, _ = p.Write([]byte{b})
	}
	lines := s.active()
	if (*lines)[0][0].R != '한' {
		t.Errorf("split UTF-8 rune = %q, want '한'", (*lines)[0][0].R)
	}
}

func TestInsertDeleteLines(t *testing.T) {
	s := NewScreen(10, 4)
	feed(s, "r0\r\nr1\r\nr2\r\nr3")
	feed(s, "\x1b[3;1H") // row3 col1 (1-based) -> cursor row index 2
	feed(s, "\x1b[1L")   // insert 1 blank line at row index 2
	if got := rowText(s, 2); got != "" {
		t.Errorf("inserted row2 = %q, want blank", got)
	}
	if got := rowText(s, 3); got != "r2" {
		t.Errorf("row3 after IL = %q, want %q", got, "r2")
	}
}

func TestRenderResyncContainsContent(t *testing.T) {
	s := NewScreen(10, 2)
	feed(s, "aaa\r\nbbb")
	out := string(s.RenderResync())
	if !strings.Contains(out, "aaa") || !strings.Contains(out, "bbb") {
		t.Errorf("RenderResync missing content: %q", out)
	}
	// The stream must end by positioning the cursor where the model has it:
	// after "bbb" on row 2 that is CUP 2;4 (1-based).
	if !strings.HasSuffix(out, "\x1b[2;4H") {
		t.Errorf("RenderResync must end with CUP 2;4, tail = %q", out[max(0, len(out)-12):])
	}
}

func TestRenderResyncWrittenSpacesKeepBackground(t *testing.T) {
	s := NewScreen(10, 2)
	// TUIs paint status bars, selections and coloured regions with space
	// characters carrying an explicit background. Those cells were genuinely
	// written, so a resync must honour the stored background (a real terminal
	// renders it too). Only never-written/erased cells (R == 0) fall back to
	// the default background.
	feed(s, "\x1b[41m   \x1b[0m")
	out := string(s.RenderResync())
	if !strings.Contains(out, "41") {
		t.Errorf("RenderResync dropped the written-space background (41): %q", out)
	}
}

func TestRenderResyncErasedCellsStillUseDefaultBackground(t *testing.T) {
	// The written-space change must not regress the ghosting fix: cells
	// cleared by ED (R == 0) carry a stale background snapshot and must still
	// render with the terminal default.
	s := NewScreen(10, 3)
	feed(s, "\x1b[41m\x1b[2J")
	out := string(s.RenderResync())
	if strings.Contains(out, "41") {
		t.Errorf("erased cells must not emit the stale background (41): %q", out)
	}
}

func TestCSIMalformedSequenceBounds(t *testing.T) {
	s := NewScreen(20, 3)
	p := NewParser(s)
	// A never-terminating CSI with an enormous parameter list must be aborted
	// at the cap instead of growing the parser's buffers without bound.
	huge := "\x1b[" + strings.Repeat("1;", 100000)
	if _, err := p.Write([]byte(huge)); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if len(p.csiParams) > maxCSIParams {
		t.Fatalf("csiParams grew beyond the cap: %d > %d", len(p.csiParams), maxCSIParams)
	}
	// The parser must stay usable afterwards.
	if _, err := p.Write([]byte("\x1b[2J\x1b[1;1Hok")); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if got := rowText(s, 0); !strings.Contains(got, "ok") {
		t.Errorf("parser did not recover after malformed sequence: row0 = %q", got)
	}
}

func TestCSIDigitOverflowSaturates(t *testing.T) {
	p := NewParser(NewScreen(10, 2))
	// 20 digits overflow int64 if accumulated without a cap.
	if _, err := p.Write([]byte("\x1b[12345678901234567890")); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if p.csiCur < 0 || p.csiCur > maxCSIParmValue*10+9 {
		t.Errorf("parameter accumulation overflowed: %d", p.csiCur)
	}
}

func TestMixedFastPathAndControlBytes(t *testing.T) {
	// A single write mixing printable runs, C0 controls, escape sequences and
	// multi-byte UTF-8 must render identically to byte-at-a-time input.
	s := NewScreen(40, 3)
	p := NewParser(s)
	_, _ = p.Write([]byte("hello\x1b[1mworld\x07!\r\n한글\x1b[0m tail"))
	if got := rowText(s, 0); got != "helloworld!" {
		t.Errorf("row0 = %q, want %q", got, "helloworld!")
	}
	// row1 holds wide runes; assert cells directly (rowText expands the wide
	// runes' continuation cells into spaces).
	lines := s.active()
	row := (*lines)[1]
	if row[0].R != '한' || row[2].R != '글' {
		t.Errorf("row1 wide runes = %q, %q, want '한', '글'", row[0].R, row[2].R)
	}
	if row[4].R != ' ' || row[5].R != 't' || row[6].R != 'a' || row[7].R != 'i' || row[8].R != 'l' {
		t.Errorf("row1 tail cells wrong, rowText = %q", rowText(s, 1))
	}
}

func TestUTF8SplitAtFastPathBoundary(t *testing.T) {
	// A multi-byte rune split across writes, with a printable run before the
	// lead byte, must still decode (the fast path must not swallow the lead).
	s := NewScreen(20, 3)
	p := NewParser(s)
	_, _ = p.Write([]byte("a\xed"))     // 'a' + lead byte of 한
	_, _ = p.Write([]byte("\x95\x9cb")) // rest of 한 + 'b'
	lines := s.active()
	row := (*lines)[0]
	if row[0].R != 'a' || row[1].R != '한' || row[3].R != 'b' {
		t.Errorf("row0 cells wrong, want 'a'/'한'/'b' at 0/1/3, rowText = %q", rowText(s, 0))
	}
}

func TestNewScreenStartsWithDefaultColors(t *testing.T) {
	// A fresh screen must start with the terminal default fg/bg, not the Go
	// zero value (0 = palette color 0 = black). Regression: shells emit
	// colored prompts (\e[32m...\e[35m...) before any SGR reset; with the
	// zero value those cells stored BG=0 and the resync painted a black box
	// behind "user@host MINGW64" on every reconnect.
	s := NewScreen(30, 3)
	feed(s, "\x1b[32mPIROGOM\x1b[0m plain")
	out := string(s.RenderResync())
	if strings.Contains(out, "40") || strings.Contains(out, "48;") {
		t.Errorf("pre-reset cells leaked a black background: %q", out)
	}
	if !strings.Contains(out, "PIROGOM") || !strings.Contains(out, "plain") {
		t.Errorf("missing content: %q", out)
	}
}

func TestNewScreenPlainTextNoSGR(t *testing.T) {
	// Text written before any SGR at all must render with no color escapes
	// (default fg/bg), not palette-0 black-on-black.
	s := NewScreen(20, 3)
	feed(s, "XYZ")
	out := string(s.RenderResync())
	if strings.Contains(out, "30") || strings.Contains(out, "40") {
		t.Errorf("plain text on fresh screen emitted SGR colors: %q", out)
	}
	if !strings.Contains(out, "XYZ") {
		t.Errorf("missing content: %q", out)
	}
}

func TestRestoreCursorBeforeSaveUsesDefaultColors(t *testing.T) {
	// DECRC without a preceding DECSC must not resurrect the zero-value
	// (black) SGR state either.
	s := NewScreen(20, 3)
	s.RestoreCursor()
	feed(s, "Q")
	out := string(s.RenderResync())
	if strings.Contains(out, "30") || strings.Contains(out, "40") {
		t.Errorf("restore-before-save leaked black colors: %q", out)
	}
}

func TestRenderResyncBlankCellsUseDefaultBackground(t *testing.T) {
	s := NewScreen(10, 3)
	// Set a red background then erase the screen: every blank cell in the
	// model now carries the stale red background. A live stream would repaint
	// these cells, but a resync renders the grid verbatim, so blank cells must
	// render with the terminal default background instead of the stored one.
	feed(s, "\x1b[41m\x1b[2J")
	out := string(s.RenderResync())
	if strings.Contains(out, "41") {
		t.Errorf("RenderResync emitted stale background (41) for blank cells: %q", out)
	}
	// Blank rows keep their place but are not padded with spaces: a reflowing
	// client would treat the padding as content and shift text on resize.
	if strings.Count(out, "\r\n") != 2 {
		t.Errorf("RenderResync did not keep all rows: %q", out)
	}
	if strings.Contains(out, " ") {
		t.Errorf("RenderResync padded blank rows: %q", out)
	}
}

func TestRenderResyncAltBufferOmitsScrollback(t *testing.T) {
	s := NewScreen(20, 3)
	// Build main-buffer scrollback (rows=3, so early lines scroll off).
	feed(s, "old1\r\nold2\r\nold3\r\nold4")
	// Switch to the alternate buffer and render a TUI screen there.
	feed(s, "\x1b[?1049h")
	feed(s, "ALTSCREEN")

	out := string(s.RenderResync())
	if strings.Contains(out, "old1") || strings.Contains(out, "old2") || strings.Contains(out, "old4") {
		t.Errorf("RenderResync must omit main-buffer scrollback while the alt buffer is active, got %q", out)
	}
	if !strings.Contains(out, "ALTSCREEN") {
		t.Errorf("RenderResync must include the active (alt) screen, got %q", out)
	}
}

func TestPreamble(t *testing.T) {
	s := NewScreen(10, 3)
	feed(s, "\x1b[?1049h\x1b[?2004h\x1b[?1006h")
	pre := string(s.Preamble())
	for _, want := range []string{"\x1b[?1049h", "\x1b[?2004h", "\x1b[?1006h"} {
		if !strings.Contains(pre, want) {
			t.Errorf("preamble missing %q: %q", want, pre)
		}
	}
	// Alternate buffer must come before other modes.
	if strings.Index(pre, "\x1b[?1049h") > strings.Index(pre, "\x1b[?2004h") {
		t.Error("alt buffer mode should be emitted before bracketed paste")
	}
}

func TestDeferredAutowrap(t *testing.T) {
	s := NewScreen(5, 3)
	feed(s, "abcdef") // 6 chars into 5-wide screen
	// After 5 chars the cursor is pending-wrap at the last column; the 6th
	// char wraps to the next line.
	if got := rowText(s, 0); got != "abcde" {
		t.Errorf("row0 = %q, want %q", got, "abcde")
	}
	if got := rowText(s, 1); got != "f" {
		t.Errorf("row1 = %q, want %q", got, "f")
	}
}

func TestHardReset(t *testing.T) {
	s := NewScreen(10, 3)
	feed(s, "content\x1b[?1049h")
	feed(s, "\x1b[2J\x1b[?1049l\x1bc")
	if s.AltBuffer() {
		t.Error("hard reset should leave alt buffer")
	}
	if len(s.ActiveModes()) != 0 {
		t.Errorf("hard reset should clear modes, got %v", s.ActiveModes())
	}
	if got := rowText(s, 0); got != "" {
		t.Errorf("row0 after reset = %q, want empty", got)
	}
}
