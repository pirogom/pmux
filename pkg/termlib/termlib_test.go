package termlib

import (
	"fmt"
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
	row := lines[y].Cells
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
	history := s.main.lines[:s.main.base]
	out := make([]string, 0, len(history))
	for _, line := range history {
		var sb strings.Builder
		for _, c := range line.Cells {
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
	if lines[2].Cells[4].R != 'X' {
		t.Errorf("cell (4,2) = %q, want 'X'", lines[2].Cells[4].R)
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
	cell := lines[0].Cells[0]
	if cell.FG != 1 {
		t.Errorf("fg = %d, want 1 (red)", cell.FG)
	}
	feed(s, "\r\n\x1b[38;2;10;20;30mT")
	cell = lines[1].Cells[0]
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
	feed(s, "\x1b[Halt content") // the cursor position carries over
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
	row := lines[0].Cells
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
	if lines[0].Cells[0].R != '한' {
		t.Errorf("split UTF-8 rune = %q, want '한'", lines[0].Cells[0].R)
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
	if !strings.HasSuffix(out, "\x1b[2;4H\x1b[0m") {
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

func TestRenderResyncErasedCellsKeepBackground(t *testing.T) {
	// Programs paint whole regions by erasing with a background color, and
	// nothing repaints them after a resync.
	s := NewScreen(10, 3)
	feed(s, "\x1b[41m\x1b[2J\x1b[0m")
	out := string(s.RenderResync())
	if got := strings.Count(out, "\x1b[0;41m\x1b[10X"); got != 3 {
		t.Errorf("painted rows = %d, want 3: %q", got, out)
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
	if len(p.params) > maxCSIParams {
		t.Fatalf("csiParams grew beyond the cap: %d > %d", len(p.params), maxCSIParams)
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
	if v := p.params[0].value; v < 0 || v > maxCSIParmValue*10+9 {
		t.Errorf("parameter accumulation overflowed: %d", v)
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
	row := lines[1].Cells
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
	row := lines[0].Cells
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
	s.restoreCursor()
	feed(s, "Q")
	out := string(s.RenderResync())
	if strings.Contains(out, "30") || strings.Contains(out, "40") {
		t.Errorf("restore-before-save leaked black colors: %q", out)
	}
}

func TestRenderResyncDoesNotPadBlankRows(t *testing.T) {
	// Blank rows keep their place but are not padded with spaces: a reflowing
	// client would treat the padding as content and shift text on resize.
	s := NewScreen(10, 3)
	feed(s, "\x1b[3;1H")
	out := string(s.RenderResync())
	if strings.Count(out, "\r\n") != 2 {
		t.Errorf("RenderResync did not keep all rows: %q", out)
	}
	if strings.Contains(out, " ") {
		t.Errorf("RenderResync padded blank rows: %q", out)
	}
}

func TestRenderResyncAltBufferKeepsMainBuffer(t *testing.T) {
	s := NewScreen(20, 3)
	feed(s, "old1\r\nold2\r\nold3\r\nold4")
	feed(s, "\x1b[?1049h\x1b[HALTSCREEN")

	// The main buffer must be there when the program leaves the alternate one,
	// but must not leak into it.
	main, alt, ok := strings.Cut(string(s.RenderResync()), "\x1b[?1047h")
	if !ok || !strings.Contains(main, "old1") || !strings.Contains(main, "old4") {
		t.Errorf("main buffer missing: %q", main)
	}
	if strings.Contains(alt, "old") || !strings.Contains(alt, "ALTSCREEN") {
		t.Errorf("alternate buffer wrong: %q", alt)
	}
}

func TestRenderResyncModes(t *testing.T) {
	s := NewScreen(10, 3)
	feed(s, "\x1b[?1049h\x1b[?2004h\x1b[?1006h\x1b[?25l\x1b[?7l")
	out := string(s.RenderResync())
	for _, want := range []string{"\x1b[?1047h", "\x1b[?2004h", "\x1b[?1006h", "\x1b[?25l", "\x1b[?7l"} {
		if !strings.Contains(out, want) {
			t.Errorf("resync missing %q: %q", want, out)
		}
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

// The cursor stays on its character when the line it is on is rewrapped, as in
// the ConPTY host.
func TestResizeKeepsCursorOnCharacter(t *testing.T) {
	s := NewScreen(100, 10)
	p := NewParser(s)
	_, _ = p.Write([]byte("banner\r\n" + strings.Repeat("p", 57) + "abcd"))
	for _, want := range []struct{ cols, x, y int }{{30, 1, 3}, {50, 11, 2}, {100, 61, 1}} {
		if s.Resize(want.cols, 10) {
			if seq := string(p.ResizeSequence()); seq != fmt.Sprintf("\x1b[%d;%dH", want.y+1, want.x+1) {
				t.Errorf("cols %d: sequence %q", want.cols, seq)
			}
		}
		if x, y := s.Cursor(); x != want.x || y != want.y {
			t.Errorf("cols %d: cursor (%d,%d), want (%d,%d)", want.cols, x, y, want.x, want.y)
		}
	}
}

func TestClearHistory(t *testing.T) {
	s := NewScreen(20, 3)
	p := NewParser(s)
	_, _ = p.Write([]byte("a\r\nb\r\nc\r\nd\r\ne\x1b[3"))
	if p.ClearHistory() != nil {
		t.Fatal("cleared inside an unfinished sequence")
	}
	_, _ = p.Write([]byte("1m"))
	x, y := s.Cursor()
	if string(p.ClearHistory()) != "\x1b[3J" {
		t.Fatal("no sequence for the clients")
	}
	if s.main.base != 0 || len(s.main.lines) != 3 {
		t.Fatalf("history left: base %d, %d lines", s.main.base, len(s.main.lines))
	}
	if cx, cy := s.Cursor(); cx != x || cy != y {
		t.Fatalf("cursor moved to (%d,%d)", cx, cy)
	}
}

func TestLinksOutliveTheTable(t *testing.T) {
	s := NewScreen(20, 3)
	s.SetHistory(10)
	p := NewParser(s)
	for i := 0; i < 3*maxLinks; i++ {
		_, _ = p.Write([]byte(fmt.Sprintf("\x1b]8;;http://x/%d\x07a\x1b]8;;\x07\r\n", i)))
	}
	out := string(p.Resync())
	for i := 3*maxLinks - 12; i < 3*maxLinks; i++ {
		if !strings.Contains(out, fmt.Sprintf("http://x/%d\x07", i)) && !strings.Contains(out, fmt.Sprintf("http://x/%d\x1b", i)) {
			t.Fatalf("link %d is lost", i)
		}
	}
	if len(s.links) > maxLinks || len(s.linkIDs) > maxLinks {
		t.Fatalf("%d links, %d ids", len(s.links), len(s.linkIDs))
	}
}
