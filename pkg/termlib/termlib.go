// Package termlib implements a headless VT/xterm-compatible terminal screen
// model. It consumes the raw byte stream produced by a ConPTY and maintains
// the screen state a real terminal would render: the visible cell grid, the
// cursor, active DEC private modes, and the scrollback history of the main
// buffer.
//
// The model is a "shadow" of the pane's screen. The pmux daemon uses it to
// resynchronise reconnecting clients from parsed state instead of replaying
// the raw byte stream as if it were a screen state — replaying raw bytes
// diverges from the live screen for incremental TUI updates (claude, vim,
// ...), which is what produced ghosting after a sleep/wake reconnect.
//
// The parser deliberately covers the sequences TUIs actually emit (cursor
// addressing, erase, SGR, DEC private modes, scroll regions, the alternate
// buffer, insert/delete line & character). Unknown or unsupported sequences
// are ignored rather than corrupting the grid.
package termlib

// Attribute bit flags stored in Cell.Attr.
const (
	AttrBold uint16 = 1 << iota
	AttrFaint
	AttrItalic
	AttrUnderline
	AttrBlink
	AttrReverse
	AttrInvisible
	AttrStrike
)

// Color encoding for Cell.FG / Cell.BG:
//
//	colorDefault        (-1)       terminal default color
//	0 .. 255                        256-color palette index
//	>= colorTrueColorBase           truecolor, packed 0x01RRGGBB
const (
	colorDefault       int32 = -1
	colorTrueColorBase int32 = 1 << 24
)

// packTrueColor packs an 8-bit-per-channel RGB value into the color encoding.
func packTrueColor(r, g, b uint8) int32 {
	return colorTrueColorBase | int32(r)<<16 | int32(g)<<8 | int32(b)
}

// Cell is a single terminal cell.
type Cell struct {
	R    rune // 0 means blank
	FG   int32
	BG   int32
	Attr uint16
}

// Line is one row of cells.
type Line []Cell

// defaultCell returns the blank cell used to clear regions. It carries the
// given background so erased areas paint with the active background color.
func defaultCell(bg int32) Cell {
	return Cell{R: 0, FG: colorDefault, BG: bg, Attr: 0}
}

// Screen is the terminal state model. It is not safe for concurrent use; the
// owning Pane serialises access.
type Screen struct {
	cols, rows int

	// The two buffers; only one is active at a time. The alternate buffer has
	// no scrollback.
	main   []Line
	alt    []Line
	useAlt bool

	// Cursor (0-based row/col).
	cx, cy int

	// wrapPending implements the deferred autowrap used by xterm/VT parsers:
	// after writing the last column the cursor stays put and the *next*
	// printable character wraps to the next line instead of overwriting.
	wrapPending bool

	// Current SGR state applied to newly written cells.
	fg, bg int32
	attr   uint16

	// Scroll region, 0-based inclusive.
	top, bot int

	// Origin mode (DECOM). When set, CUP/VPA address relative to the scroll
	// region instead of the whole screen.
	originMode bool

	// Saved cursor/attributes for the DECSC/DECRC (save/restore) pair.
	savedCX, savedCY int
	savedFG, savedBG int32
	savedAttr        uint16

	// Scrollback: lines that scrolled off the top of the MAIN buffer.
	scrollback      []Line
	scrollbackLimit int

	// Active DEC private modes, used to build the attach preamble.
	modes map[int]bool
}

// NewScreen creates a screen model of the given size with an empty grid.
func NewScreen(cols, rows int) *Screen {
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	s := &Screen{
		cols: cols,
		rows: rows,
		// Match the client's xterm.js scrollback default so the resync never
		// sends more history than the client would retain. Cell-based storage is
		// far heavier per line than a raw byte ring, so this bound keeps the
		// per-pane footprint reasonable.
		scrollbackLimit: 1000,
		modes:           make(map[int]bool),
		// Start from the terminal default colors, NOT the Go zero value: 0 is
		// palette color 0 (black), not colorDefault (-1). Shells emit colored
		// prompts (e.g. \e[32m...\e[35m...) before any SGR reset, so leaving
		// this at zero would leak a black background into every cell written
		// before the first \e[0m — a visible black box behind the prompt in
		// resync renders. savedFG/savedBG must match so a DECRC before any
		// DECSC cannot resurrect the zero value either.
		fg:      colorDefault,
		bg:      colorDefault,
		savedFG: colorDefault,
		savedBG: colorDefault,
	}
	s.main = s.newLines(rows)
	s.alt = s.newLines(rows)
	s.top = 0
	s.bot = rows - 1
	return s
}

func (s *Screen) newLines(n int) []Line {
	lines := make([]Line, n)
	for i := range lines {
		lines[i] = s.newRow()
	}
	return lines
}

func (s *Screen) newRow() Line {
	row := make([]Cell, s.cols)
	for i := range row {
		row[i] = defaultCell(s.bg)
	}
	return row
}

// Size returns the current grid dimensions.
func (s *Screen) Size() (cols, rows int) { return s.cols, s.rows }

// Cursor returns the 0-based cursor position.
func (s *Screen) Cursor() (x, y int) { return s.cx, s.cy }

// AltBuffer reports whether the alternate buffer is currently active.
func (s *Screen) AltBuffer() bool { return s.useAlt }

// Resize changes the grid dimensions, preserving as much content as possible.
func (s *Screen) Resize(cols, rows int) {
	if cols < 1 || rows < 1 {
		return
	}
	if cols == s.cols && rows == s.rows {
		return
	}

	s.resizeBuffer(&s.main, cols, rows)
	s.resizeBuffer(&s.alt, cols, rows)
	s.resizeScrollback(cols)

	s.cols = cols
	s.rows = rows
	s.top = 0
	s.bot = rows - 1
	s.clampCursor()
}

func (s *Screen) resizeBuffer(lines *[]Line, cols, rows int) {
	old := *lines
	for len(old) < rows {
		old = append(old, s.newRow())
	}
	if len(old) > rows {
		old = old[:rows]
	}
	for i := range old {
		row := old[i]
		if len(row) < cols {
			nr := make([]Cell, cols)
			copy(nr, row)
			for j := len(row); j < cols; j++ {
				nr[j] = defaultCell(s.bg)
			}
			old[i] = nr
		} else if len(row) > cols {
			old[i] = row[:cols]
		}
	}
	*lines = old
}

func (s *Screen) resizeScrollback(cols int) {
	for i := range s.scrollback {
		row := s.scrollback[i]
		if len(row) < cols {
			nr := make([]Cell, cols)
			copy(nr, row)
			for j := len(row); j < cols; j++ {
				nr[j] = defaultCell(s.bg)
			}
			s.scrollback[i] = nr
		} else if len(row) > cols {
			s.scrollback[i] = row[:cols]
		}
	}
}

// active returns the currently visible buffer.
func (s *Screen) active() *[]Line {
	if s.useAlt {
		return &s.alt
	}
	return &s.main
}

func (s *Screen) clampCursor() {
	if s.cx < 0 {
		s.cx = 0
	}
	if s.cx >= s.cols {
		s.cx = s.cols - 1
	}
	if s.cy < 0 {
		s.cy = 0
	}
	if s.cy >= s.rows {
		s.cy = s.rows - 1
	}
	s.wrapPending = false
}

// SetCursor moves the cursor to an absolute position (0-based). In origin mode
// (DECOM) the position is relative to the scroll region and confined to it; in
// normal mode it addresses the whole screen and is confined only by the screen
// bounds. Confining to the scroll region in normal mode would corrupt DECSTBM's
// "cursor to home" and absolute CUP addressing.
func (s *Screen) SetCursor(x, y int) {
	if x < 0 {
		x = 0
	}
	if x >= s.cols {
		x = s.cols - 1
	}
	if s.originMode {
		y += s.top
		if y < s.top {
			y = s.top
		}
		if y > s.bot {
			y = s.bot
		}
	} else {
		if y < 0 {
			y = 0
		}
		if y >= s.rows {
			y = s.rows - 1
		}
	}
	s.cx = x
	s.cy = y
	s.wrapPending = false
}

// MoveCursor moves the cursor by a relative delta, clamping at the edges.
func (s *Screen) MoveCursor(dx, dy int) {
	s.SetCursor(s.cx+dx, s.cy+dy)
}

// carriageReturn resets the column to 0.
func (s *Screen) carriageReturn() {
	s.cx = 0
	s.wrapPending = false
}

// lineFeed moves the cursor down one line, scrolling when past the bottom of
// the scroll region.
func (s *Screen) lineFeed() {
	if s.cy == s.bot {
		s.scrollUp(1)
	} else if s.cy < s.rows-1 {
		s.cy++
	}
	s.wrapPending = false
}

// backspace moves the cursor left one column (without wrapping).
func (s *Screen) backspace() {
	if s.cx > 0 {
		s.cx--
	}
	s.wrapPending = false
}

// reverseIndex moves the cursor up one line; when already at the top of the
// scroll region it scrolls the region down instead (ESC M).
func (s *Screen) reverseIndex() {
	if s.cy == s.top {
		s.scrollDown(1)
	} else if s.cy > 0 {
		s.cy--
	}
	s.wrapPending = false
}

// tab advances the cursor to the next 8-column tab stop.
func (s *Screen) tab() {
	next := (s.cx/8 + 1) * 8
	if next >= s.cols {
		s.cx = s.cols - 1
		s.wrapPending = true
	} else {
		s.cx = next
	}
	s.wrapPending = false
}

// scrollUp scrolls the active buffer's scroll region up by n lines, filling the
// freed lines at the bottom with blanks. When scrolling the main buffer's full
// height, the lines leaving the top are pushed onto the scrollback.
func (s *Screen) scrollUp(n int) {
	lines := s.active()
	if n <= 0 {
		return
	}
	if n > s.bot-s.top+1 {
		n = s.bot - s.top + 1
	}

	// Only the main buffer contributes to scrollback, and only when the whole
	// screen (not a sub-region) scrolls. Capture the departing lines BEFORE the
	// shift overwrites them.
	if !s.useAlt && s.top == 0 && s.bot == s.rows-1 {
		for i := 0; i < n; i++ {
			s.pushScrollback((*lines)[s.top+i])
		}
	}

	// Shift the region's rows up by n, then blank the freed lines at the bottom.
	copy((*lines)[s.top:s.bot-n+1], (*lines)[s.top+n:s.bot+1])
	for y := s.bot - n + 1; y <= s.bot; y++ {
		(*lines)[y] = s.newRow()
	}
}

// scrollDown scrolls the scroll region down by n lines, filling the freed lines
// at the top with blanks.
func (s *Screen) scrollDown(n int) {
	lines := s.active()
	if n <= 0 {
		return
	}
	if n > s.bot-s.top+1 {
		n = s.bot - s.top + 1
	}
	for i := 0; i < n; i++ {
		copy((*lines)[s.top+1:s.bot+1], (*lines)[s.top:s.bot])
		(*lines)[s.top] = s.newRow()
	}
}

func (s *Screen) pushScrollback(line Line) {
	if s.scrollbackLimit <= 0 {
		return
	}
	// Store a copy so later mutations of the live grid cannot alias it.
	cp := make(Line, len(line))
	copy(cp, line)
	s.scrollback = append(s.scrollback, cp)
	if len(s.scrollback) > s.scrollbackLimit {
		s.scrollback = s.scrollback[len(s.scrollback)-s.scrollbackLimit:]
	}
}

// Scrollback returns the stored main-buffer history (oldest first).
func (s *Screen) Scrollback() []Line { return s.scrollback }

// SetScrollRegion sets the DECSTBM scroll region (1-based, inclusive as sent by
// the terminal). Resets the cursor to home unless keepCursor is true.
func (s *Screen) SetScrollRegion(top, bottom int) {
	if top < 1 {
		top = 1
	}
	if bottom > s.rows {
		bottom = s.rows
	}
	if top >= bottom {
		return // invalid regions are ignored per VT behavior
	}
	s.top = top - 1
	s.bot = bottom - 1
	s.SetCursor(0, 0)
}

// SetCursorVisibility sets mode 25 (cursor visibility).
func (s *Screen) SetCursorVisibility(visible bool) { s.setMode(25, visible) }

func (s *Screen) setMode(m int, on bool) {
	if on {
		s.modes[m] = true
	} else {
		delete(s.modes, m)
	}
}

// ActiveModes returns the set of active DEC private mode numbers.
func (s *Screen) ActiveModes() []int {
	out := make([]int, 0, len(s.modes))
	for m := range s.modes {
		out = append(out, m)
	}
	return out
}

// hardReset restores the screen to its power-on state (ESC c / DECSTR). It is
// rarely emitted, but must not leave the shadow model in a stale state.
func (s *Screen) hardReset() {
	s.useAlt = false
	s.main = s.newLines(s.rows)
	s.alt = s.newLines(s.rows)
	s.cx, s.cy = 0, 0
	s.wrapPending = false
	s.fg, s.bg, s.attr = colorDefault, colorDefault, 0
	s.top = 0
	s.bot = s.rows - 1
	s.originMode = false
	s.scrollback = nil
	s.modes = make(map[int]bool)
}

// setAltBuffer switches between the main and alternate buffers, emulating the
// DECSET 1049 / 47 / 1047 semantics (1049 also saves the cursor and clears the
// alternate buffer; 47/1047 do not clear).
func (s *Screen) setAltBuffer(on bool, clear bool) {
	if on == s.useAlt {
		return
	}
	if on {
		// Entering alternate buffer: save main cursor, optionally clear alt.
		s.savedCX, s.savedCY = s.cx, s.cy
		s.savedFG, s.savedBG, s.savedAttr = s.fg, s.bg, s.attr
		if clear {
			s.alt = s.newLines(s.rows)
		}
		s.useAlt = true
		s.top = 0
		s.bot = s.rows - 1
		s.SetCursor(0, 0)
	} else {
		// Leaving alternate buffer: restore main cursor.
		s.useAlt = false
		s.top = 0
		s.bot = s.rows - 1
		s.SetCursor(s.savedCX, s.savedCY)
	}
}

// PutRune writes a single rune at the cursor applying deferred autowrap, then
// advances the cursor. Combining/zero-width runes are ignored.
func (s *Screen) PutRune(r rune) {
	w := runeWidth(r)
	if w == 0 {
		return
	}

	// Deferred wrap: if the previous char filled the last column, wrap first.
	if s.wrapPending {
		s.cx = 0
		s.cy++
		if s.cy > s.bot {
			s.scrollUp(1)
			s.cy = s.bot
		} else if s.cy >= s.rows {
			s.cy = s.rows - 1
		}
		s.wrapPending = false
	}

	// A wide rune that does not fit in the remaining columns is clipped to the
	// last column (matches common terminal behavior of not splitting it).
	if s.cx >= s.cols {
		s.cx = s.cols - 1
	}

	line := (*s.active())[s.cy]
	line[s.cx] = Cell{R: r, FG: s.fg, BG: s.bg, Attr: s.attr}
	if w == 2 && s.cx+1 < s.cols {
		line[s.cx+1] = defaultCell(s.bg) // continuation placeholder (blank)
		s.cx += 2
	} else {
		s.cx += 1
	}
	if s.cx >= s.cols {
		s.cx = s.cols - 1
		s.wrapPending = true
	}
}

// PutString writes a string rune by rune.
func (s *Screen) PutString(str string) {
	for _, r := range str {
		s.PutRune(r)
	}
}

// EraseLine clears cells in the current row according to mode:
// 0 = cursor..end, 1 = start..cursor, 2 = whole row.
func (s *Screen) EraseLine(mode int) {
	line := (*s.active())[s.cy]
	switch mode {
	case 0:
		for x := s.cx; x < s.cols; x++ {
			line[x] = defaultCell(s.bg)
		}
	case 1:
		for x := 0; x <= s.cx && x < s.cols; x++ {
			line[x] = defaultCell(s.bg)
		}
	case 2:
		for x := 0; x < s.cols; x++ {
			line[x] = defaultCell(s.bg)
		}
	}
	s.wrapPending = false
}

// EraseDisplay clears cells of the visible grid according to mode:
// 0 = cursor..end (incl. rest of current row), 1 = start..cursor, 2 = whole
// screen, 3 = whole screen + scrollback.
func (s *Screen) EraseDisplay(mode int) {
	lines := s.active()
	blank := func(y int) {
		row := (*lines)[y]
		for x := 0; x < s.cols; x++ {
			row[x] = defaultCell(s.bg)
		}
	}
	switch mode {
	case 0:
		s.EraseLine(0)
		for y := s.cy + 1; y < s.rows; y++ {
			blank(y)
		}
	case 1:
		for y := 0; y < s.cy; y++ {
			blank(y)
		}
		s.EraseLine(1)
	case 2:
		for y := 0; y < s.rows; y++ {
			blank(y)
		}
		s.SetCursor(0, 0)
	case 3:
		for y := 0; y < s.rows; y++ {
			blank(y)
		}
		s.scrollback = nil
		s.SetCursor(0, 0)
	}
	s.wrapPending = false
}

// InsertLines inserts n blank lines at the cursor row within the scroll region,
// pushing existing content down (scrolling if needed).
func (s *Screen) InsertLines(n int) {
	if n <= 0 || s.cy < s.top || s.cy > s.bot {
		return
	}
	lines := s.active()
	n = min(n, s.bot-s.cy+1)
	copy((*lines)[s.cy+n:s.bot+1], (*lines)[s.cy:s.bot-n+1])
	for y := s.cy; y < s.cy+n; y++ {
		(*lines)[y] = s.newRow()
	}
}

// DeleteLines removes n lines at the cursor row within the scroll region,
// pulling content up and filling the bottom with blanks.
func (s *Screen) DeleteLines(n int) {
	if n <= 0 || s.cy < s.top || s.cy > s.bot {
		return
	}
	lines := s.active()
	n = min(n, s.bot-s.cy+1)
	copy((*lines)[s.cy:s.bot-n+1], (*lines)[s.cy+n:s.bot+1])
	for y := s.bot - n + 1; y <= s.bot; y++ {
		(*lines)[y] = s.newRow()
	}
}

// EraseChars clears n cells starting at the cursor (ECH).
func (s *Screen) EraseChars(n int) {
	if n <= 0 {
		return
	}
	line := (*s.active())[s.cy]
	n = min(n, s.cols-s.cx)
	for x := s.cx; x < s.cx+n; x++ {
		line[x] = defaultCell(s.bg)
	}
}

// InsertChars inserts n blank cells at the cursor, shifting the rest right.
func (s *Screen) InsertChars(n int) {
	if n <= 0 {
		return
	}
	line := (*s.active())[s.cy]
	n = min(n, s.cols-s.cx)
	copy(line[s.cx+n:s.cols], line[s.cx:s.cols-n])
	for x := s.cx; x < s.cx+n; x++ {
		line[x] = defaultCell(s.bg)
	}
}

// DeleteChars removes n cells at the cursor, shifting the rest left.
func (s *Screen) DeleteChars(n int) {
	if n <= 0 {
		return
	}
	line := (*s.active())[s.cy]
	n = min(n, s.cols-s.cx)
	copy(line[s.cx:s.cols-n], line[s.cx+n:s.cols])
	for x := s.cols - n; x < s.cols; x++ {
		line[x] = defaultCell(s.bg)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// SaveCursor stores the current cursor and SGR state (DECSC).
func (s *Screen) SaveCursor() {
	s.savedCX, s.savedCY = s.cx, s.cy
	s.savedFG, s.savedBG, s.savedAttr = s.fg, s.bg, s.attr
}

// RestoreCursor reloads the state saved by SaveCursor (DECRC).
func (s *Screen) RestoreCursor() {
	s.SetCursor(s.savedCX, s.savedCY)
	s.fg, s.bg, s.attr = s.savedFG, s.savedBG, s.savedAttr
}

// SetSGR applies a parsed SGR parameter list to the current state.
func (s *Screen) SetSGR(params []int) {
	if len(params) == 0 {
		params = []int{0}
	}
	for i := 0; i < len(params); i++ {
		p := params[i]
		switch {
		case p == 0:
			s.fg, s.bg, s.attr = colorDefault, colorDefault, 0
		case p == 1:
			s.attr |= AttrBold
		case p == 2:
			s.attr |= AttrFaint
		case p == 3:
			s.attr |= AttrItalic
		case p == 4:
			s.attr |= AttrUnderline
		case p == 5 || p == 6:
			s.attr |= AttrBlink
		case p == 7:
			s.attr |= AttrReverse
		case p == 8:
			s.attr |= AttrInvisible
		case p == 9:
			s.attr |= AttrStrike
		case p == 22:
			s.attr &^= AttrBold | AttrFaint
		case p == 23:
			s.attr &^= AttrItalic
		case p == 24:
			s.attr &^= AttrUnderline
		case p == 25:
			s.attr &^= AttrBlink
		case p == 27:
			s.attr &^= AttrReverse
		case p == 28:
			s.attr &^= AttrInvisible
		case p == 29:
			s.attr &^= AttrStrike
		case p == 38, p == 48, p == 58:
			// Extended color: 38;5;n / 38;2;r;g;b (and underline variant 58).
			if i+1 >= len(params) {
				return
			}
			kind := params[i+1]
			switch kind {
			case 5:
				if i+2 < len(params) {
					c := int32(params[i+2] & 0xFF)
					if p == 38 {
						s.fg = c
					} else if p == 48 {
						s.bg = c
					}
					i += 2
				}
			case 2:
				if i+4 < len(params) {
					c := packTrueColor(uint8(params[i+2]&0xFF), uint8(params[i+3]&0xFF), uint8(params[i+4]&0xFF))
					if p == 38 {
						s.fg = c
					} else if p == 48 {
						s.bg = c
					}
					i += 4
				}
			}
		case p == 39:
			s.fg = colorDefault
		case p == 49:
			s.bg = colorDefault
		case p >= 30 && p <= 37:
			s.fg = int32(p - 30)
		case p >= 40 && p <= 47:
			s.bg = int32(p - 40)
		case p >= 90 && p <= 97:
			s.fg = int32(p-90) + 8
		case p >= 100 && p <= 107:
			s.bg = int32(p-100) + 8
		}
	}
}
