// Package termlib implements a headless VT/xterm-compatible terminal screen
// model. It consumes the raw byte stream produced by a ConPTY and maintains
// the screen state a real terminal would render: both screen buffers, the
// cursor, the active modes, and the history of the main buffer.
//
// The model is a "shadow" of the pane's screen. The pmux daemon uses it to
// resynchronise reconnecting clients from parsed state instead of replaying
// the raw byte stream, which would need every byte since the pane started.
//
// Clients render with xterm.js, and nothing repaints the screen after a resync:
// the bundled ConPTY host emits no output on resize, and a shell only redraws
// when a key is pressed. The model therefore follows xterm.js behaviour, quirks
// included; frontend/test/resync.test.mjs compares the two.
package termlib

import "strings"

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
	AttrOverline

	// The underline style (1 single .. 5 dashed) takes three bits.
	underlineShift        = 9
	underlineMask  uint16 = 7 << underlineShift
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
	// R is the character: 0 means blank, and values from clusterBase index
	// Screen.clusters (a character with combining marks).
	R    rune
	FG   int32
	BG   int32
	Attr uint16
	Link uint16 // hyperlink (OSC 8): index into Screen.links plus one, 0 = none
	W    uint8  // columns taken: 2 wide, 0 second half of a wide character
}

const (
	clusterBase rune = 0x200000
	maxClusters      = 1 << 16
	maxCluster       = 64 // bytes
	maxLinks         = 4096
)

// blankCell is an erased cell. Erasing paints with the current background.
func blankCell(bg int32) Cell {
	return Cell{FG: colorDefault, BG: bg, W: 1}
}

// pen is the SGR state applied to newly written cells.
type pen struct {
	fg, bg int32
	attr   uint16
}

// Colors start from the terminal default, NOT the Go zero value: 0 is palette
// color 0 (black).
var defaultPen = pen{fg: colorDefault, bg: colorDefault}

// DefaultHistory matches xterm.js's scrollback default, so a resync never sends
// more history than the client retains.
const DefaultHistory = 1000

// Screen is the terminal state model. It is not safe for concurrent use; the
// owning Pane serialises access.
type Screen struct {
	cols, rows int

	main, alt *buffer
	buf       *buffer // the active one

	pen pen

	origin       bool // DECOM: rows are relative to the scroll region
	insert       bool // IRM
	noWrap       bool // DECAWM off
	cursorHidden bool // DECTCEM off
	appKeypad    bool // DECKPAM
	cursorStyle  int  // DECSCUSR, 0 = default
	graphics     [4]bool
	charset      int // the G-set in use

	// Width of the character just printed, 0 after anything else: a combining
	// mark only joins a character it directly follows.
	joinWidth int

	// Other active DEC private modes (mouse, bracketed paste, ...).
	modes map[int]bool
	title string

	clusters   []string
	clusterIDs map[string]rune

	link    uint16   // applied to written cells; SGR does not affect it
	links   []string // "params;uri"
	linkIDs map[string]uint16
	// Entries of links that no cell uses, and how many new links to ignore
	// before searching for such entries again.
	freeLinks []uint16
	linkSkip  int
}

// NewScreen creates a screen model of the given size with an empty grid.
func NewScreen(cols, rows int) *Screen {
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	s := &Screen{cols: cols, rows: rows}
	s.reset(DefaultHistory)
	return s
}

// reset restores the power-on state.
func (s *Screen) reset(history int) {
	*s = Screen{cols: s.cols, rows: s.rows, pen: defaultPen, modes: make(map[int]bool)}
	s.main = newBuffer(s.rows, history, true)
	s.alt = newBuffer(s.rows, 0, false)
	s.buf = s.main
	s.main.fillViewport(s.cols, s.rows, colorDefault)
}

func (s *Screen) hardReset() { s.reset(s.main.history) }

// softReset implements DECSTR.
func (s *Screen) softReset() {
	b := s.buf
	b.top, b.bot = 0, s.rows-1
	b.saved = savedCursor{y: b.base, pen: defaultPen}
	s.pen, s.link = defaultPen, 0
	s.origin, s.insert, s.noWrap, s.cursorHidden, s.appKeypad = false, false, false, false, false
	s.cursorStyle = 0
	s.graphics, s.charset = [4]bool{}, 0
	for m := range s.modes {
		if !isMouseMode(m) {
			delete(s.modes, m)
		}
	}
}

// SetHistory changes how many lines leave the screen without being lost.
func (s *Screen) SetHistory(lines int) {
	s.main.history = max(lines, 0)
	s.main.trim(s.rows)
}

// Size returns the current grid dimensions.
func (s *Screen) Size() (cols, rows int) { return s.cols, s.rows }

// Cursor returns the 0-based cursor position.
func (s *Screen) Cursor() (x, y int) { return min(s.buf.x, s.cols-1), s.buf.y }

// AltBuffer reports whether the alternate buffer is currently active.
func (s *Screen) AltBuffer() bool { return s.buf == s.alt }

// Resize changes the grid dimensions, rewrapping the main buffer. It reports
// whether xterm.js, resized the same way, would leave the cursor elsewhere.
func (s *Screen) Resize(cols, rows int) (cursorMoved bool) {
	if cols < 1 || rows < 1 || (cols == s.cols && rows == s.rows) {
		return false
	}
	// Outside these conditions the cursor cannot be placed with a plain CUP.
	track := s.buf == s.main && !s.origin && cols > 1 && cols != s.cols
	var first *Line
	var offset int
	if track {
		first, offset = s.main.cursorOffset(s.cols)
	}
	s.main.resize(s.cols, s.rows, cols, rows)
	s.alt.resize(s.cols, s.rows, cols, rows)
	s.cols, s.rows = cols, rows
	if track {
		x, y := s.buf.x, s.buf.y
		s.main.moveToOffset(first, offset, cols, rows)
		cursorMoved = x != s.buf.x || y != s.buf.y
	}
	return cursorMoved
}

// active returns the visible rows of the current buffer.
func (s *Screen) active() []*Line {
	return s.buf.lines[s.buf.base : s.buf.base+s.rows]
}

func (s *Screen) line() *Line { return s.buf.row(s.buf.y) }

// erased is the cell left behind by erase and scroll operations.
func (s *Screen) erased() Cell { return blankCell(s.pen.bg) }

// --- Cursor ---

// restrict keeps the cursor on the screen, or inside the scroll region in
// origin mode. maxX is cols where a pending autowrap must survive.
func (s *Screen) restrict(maxX int) {
	b := s.buf
	b.x = min(maxX, max(0, b.x))
	if s.origin {
		b.y = min(b.bot, max(b.top, b.y))
	} else {
		b.y = min(s.rows-1, max(0, b.y))
	}
}

// setCursor moves to a 0-based position, relative to the region in origin mode.
func (s *Screen) setCursor(x, y int) {
	if s.origin {
		y += s.buf.top
	}
	s.buf.x, s.buf.y = x, y
	s.restrict(s.cols - 1)
}

func (s *Screen) moveCursor(dx, dy int) {
	s.restrict(s.cols - 1)
	s.setCursor(s.buf.x+dx, s.buf.y+dy)
}

func (s *Screen) cursorUp(n int) {
	if d := s.buf.y - s.buf.top; d >= 0 {
		n = min(d, n) // stop at the region's edge when inside it
	}
	s.moveCursor(0, -n)
}

func (s *Screen) cursorDown(n int) {
	if d := s.buf.bot - s.buf.y; d >= 0 {
		n = min(d, n)
	}
	s.moveCursor(0, n)
}

func (s *Screen) carriageReturn() { s.buf.x = 0 }

func (s *Screen) lineFeed() {
	b := s.buf
	b.y++
	if b.y == b.bot+1 {
		b.y--
		b.scroll(s.cols, s.rows, s.pen.bg, false)
	} else if b.y >= s.rows {
		b.y = s.rows - 1
	} else {
		s.line().Wrapped = false
	}
	if b.x >= s.cols {
		b.x--
	}
}

// index is a line feed that keeps the wrap state (ESC D).
func (s *Screen) index() {
	s.restrict(s.cols - 1)
	b := s.buf
	b.y++
	if b.y == b.bot+1 {
		b.y--
		b.scroll(s.cols, s.rows, s.pen.bg, false)
	} else if b.y >= s.rows {
		b.y = s.rows - 1
	}
	s.restrict(s.cols - 1)
}

// reverseIndex moves up one line, scrolling down at the top of the region.
func (s *Screen) reverseIndex() {
	s.restrict(s.cols - 1)
	b := s.buf
	if b.y == b.top {
		b.rotateDown(b.top, b.bot, 1, s.cols, s.pen.bg)
		return
	}
	b.y--
	s.restrict(s.cols - 1)
}

func (s *Screen) backspace() {
	s.restrict(s.cols - 1)
	if s.buf.x > 0 {
		s.buf.x--
	}
}

func (s *Screen) tab(n int) {
	if s.buf.x >= s.cols {
		return
	}
	for ; n > 0 && s.buf.x < s.cols-1; n-- {
		s.buf.x = min((s.buf.x/8+1)*8, s.cols-1)
	}
}

func (s *Screen) backTab(n int) {
	if s.buf.x >= s.cols {
		return
	}
	for ; n > 0 && s.buf.x > 0; n-- {
		s.buf.x = (s.buf.x - 1) / 8 * 8
	}
}

// saveCursor stores the cursor and SGR state (DECSC). The row is kept as an
// absolute line, so it follows its content into the history.
func (s *Screen) saveCursor() {
	b := s.buf
	b.saved = savedCursor{x: b.x, y: b.base + b.y, pen: s.pen}
}

func (s *Screen) restoreCursor() {
	b := s.buf
	b.x, b.y = b.saved.x, max(b.saved.y-b.base, 0)
	style := s.pen.attr & underlineMask // xterm.js does not save the style
	s.pen = b.saved.pen
	s.pen.attr = s.pen.attr&^underlineMask | style
	s.restrict(s.cols - 1)
}

// setScrollRegion sets the DECSTBM region (1-based, inclusive) and homes the
// cursor. Invalid regions are ignored.
func (s *Screen) setScrollRegion(top, bottom int) {
	if bottom <= 0 || bottom > s.rows {
		bottom = s.rows
	}
	if bottom > top {
		s.buf.top, s.buf.bot = top-1, bottom-1
		s.setCursor(0, 0)
	}
}

// useAlt switches buffers. The cursor position carries over; the alternate
// buffer starts blank every time.
func (s *Screen) useAlt(on bool) {
	if on == (s.buf == s.alt) {
		return
	}
	if on {
		s.alt.fillViewport(s.cols, s.rows, s.pen.bg)
		s.alt.x, s.alt.y = s.main.x, s.main.y
		s.buf = s.alt
		return
	}
	s.main.x, s.main.y = s.alt.x, s.alt.y
	s.alt.lines, s.alt.base = nil, 0
	s.alt.x, s.alt.y = 0, 0
	s.alt.top, s.alt.bot = 0, s.rows-1
	s.buf = s.main
}

// --- Modes ---

func isMouseMode(m int) bool {
	return m == 9 || m == 1000 || m == 1002 || m == 1003 || m == 1006 || m == 1016
}

func (s *Screen) setMode(m int, on bool) {
	// One mouse protocol and one encoding are active at a time.
	switch m {
	case 9, 1000, 1002, 1003:
		for _, other := range []int{9, 1000, 1002, 1003} {
			delete(s.modes, other)
		}
	case 1006, 1016:
		delete(s.modes, 1006)
		delete(s.modes, 1016)
	}
	if on {
		s.modes[m] = true
	} else {
		delete(s.modes, m)
	}
}

// ActiveModes returns the set of active DEC private mode numbers, other than
// those the model interprets itself.
func (s *Screen) ActiveModes() []int {
	out := make([]int, 0, len(s.modes))
	for m := range s.modes {
		out = append(out, m)
	}
	return out
}

// --- Printing ---

// decGraphics is the DEC special graphics set, from '_' to '~'.
var decGraphics = []rune("\u00a0◆▒␉␌␍␊°±␤␋┘┐┌└┼⎺⎻─⎼⎽├┤┴┬│≤≥π≠£·")

// print writes one character at the cursor and advances it.
func (s *Screen) print(r rune) {
	if s.graphics[s.charset] && r >= '_' && r <= '~' {
		r = decGraphics[r-'_']
	}
	b := s.buf
	w := runeWidth(r)
	join := w == 0 && s.joinWidth > 0
	if join {
		if b.x > 0 {
			s.combine(r)
		}
		return
	}
	s.joinWidth = w

	line := s.line()
	null := Cell{FG: s.pen.fg, BG: s.pen.bg, W: 1}
	if line.width(b.x-1) == 2 {
		line.set(b.x-1, null)
	}
	if b.x+w > s.cols {
		if !s.noWrap {
			for x := b.x; x < s.cols; x++ {
				line.set(x, null)
			}
			b.x = 0
			b.y++
			if b.y == b.bot+1 {
				b.y--
				b.scroll(s.cols, s.rows, s.pen.bg, true)
			} else {
				b.y = min(b.y, s.rows-1)
				s.line().Wrapped = true
			}
			line = s.line()
		} else {
			b.x = s.cols - 1
			if w == 2 {
				return
			}
		}
	}
	if s.insert {
		line.insert(b.x, w, null)
		if line.width(s.cols-1) == 2 {
			line.set(s.cols-1, null) // the line may be longer than the screen
		}
	}
	line.set(b.x, Cell{R: r, FG: s.pen.fg, BG: s.pen.bg, Attr: s.pen.attr, Link: s.link, W: uint8(w)})
	b.x++
	if w == 2 {
		line.set(b.x, Cell{FG: s.pen.fg, BG: s.pen.bg})
		b.x++
	}
	if b.x < s.cols && line.width(b.x) == 0 && !line.hasContent(b.x) {
		line.set(b.x, null)
	}
	b.x = min(b.x, s.cols)
}

// setLink applies an OSC 8 payload ("params;uri"); an empty URI ends the link.
func (s *Screen) setLink(link string) {
	s.link = 0
	if _, uri, ok := strings.Cut(link, ";"); !ok || uri == "" {
		return
	}
	id, ok := s.linkIDs[link]
	if !ok {
		if s.linkIDs == nil {
			s.linkIDs = make(map[string]uint16)
		}
		if len(s.links) >= maxLinks && len(s.freeLinks) == 0 {
			s.pruneLinks()
		}
		if n := len(s.freeLinks); n > 0 {
			id = s.freeLinks[n-1]
			s.freeLinks = s.freeLinks[:n-1]
			s.links[id-1] = link
		} else if len(s.links) < maxLinks {
			s.links = append(s.links, link)
			id = uint16(len(s.links))
		} else {
			return
		}
		s.linkIDs[link] = id
	}
	s.link = id
}

// pruneLinks frees the entries of links whose cells are gone. It reads every
// cell, so after finding little it is not repeated for a while.
func (s *Screen) pruneLinks() {
	if s.linkSkip > 0 {
		s.linkSkip--
		return
	}
	used := make([]bool, len(s.links)+1)
	for _, b := range []*buffer{s.main, s.alt} {
		for _, l := range b.lines {
			for i := range l.Cells {
				used[l.Cells[i].Link] = true
			}
		}
	}
	for i, link := range s.links {
		if id := uint16(i + 1); !used[id] {
			delete(s.linkIDs, link)
			s.links[i] = ""
			s.freeLinks = append(s.freeLinks, id)
		}
	}
	if len(s.freeLinks) < maxLinks/8 {
		s.linkSkip = maxLinks / 8
	}
}

// combine appends a zero-width character to the one before the cursor.
func (s *Screen) combine(r rune) {
	line := s.line()
	x := s.buf.x - 1
	if line.width(x) == 0 {
		x--
	}
	if x < 0 || x >= len(line.Cells) {
		return
	}
	text := s.text(line.Cells[x].R) + string(r)
	if len(text) > maxCluster {
		return
	}
	id, ok := s.clusterIDs[text]
	if !ok {
		if len(s.clusters) >= maxClusters {
			return
		}
		if s.clusterIDs == nil {
			s.clusterIDs = make(map[string]rune)
		}
		id = clusterBase + rune(len(s.clusters))
		s.clusters = append(s.clusters, text)
		s.clusterIDs[text] = id
	}
	line.Cells[x].R = id
}

// text returns the characters a cell value stands for.
func (s *Screen) text(r rune) string {
	if r == 0 {
		return ""
	}
	if r >= clusterBase {
		return s.clusters[r-clusterBase]
	}
	return string(r)
}

// repeat prints the previous character n more times (REP).
func (s *Screen) repeat(n int) {
	x := s.buf.x - s.joinWidth
	if s.joinWidth == 0 || x < 0 {
		return
	}
	text := s.text(s.line().Cells[x].R)
	// More than this only repeats what already fills the buffer.
	for n = min(n, s.cols*(s.rows+s.main.history)); n > 0; n-- {
		for _, r := range text {
			s.print(r)
		}
	}
}

// --- Erasing and editing ---

// eraseLine implements EL: 0 = cursor..end, 1 = start..cursor, 2 = whole row.
func (s *Screen) eraseLine(mode int) {
	s.restrict(s.cols)
	b, line := s.buf, s.line()
	switch mode {
	case 0:
		line.replace(b.x, s.cols, s.erased())
		if b.x == 0 {
			line.Wrapped = false
		}
	case 1:
		line.replace(0, b.x+1, s.erased())
	case 2:
		line.replace(0, s.cols, s.erased())
		line.Wrapped = false
	}
}

// eraseDisplay implements ED: 0 = cursor..end, 1 = start..cursor, 2 = whole
// screen, 3 = history only. The cursor does not move.
func (s *Screen) eraseDisplay(mode int) {
	s.restrict(s.cols)
	b := s.buf
	clear := func(from, to int) {
		for y := from; y < to; y++ {
			l := b.row(y)
			l.fill(s.erased())
			l.Wrapped = false
		}
	}
	switch mode {
	case 0:
		s.eraseLine(0)
		clear(b.y+1, s.rows)
	case 1:
		s.eraseLine(1)
		s.line().Wrapped = false
		// xterm.js forgets the history offset here.
		if b.x+1 >= s.cols && b.y+1 < len(b.lines) {
			b.lines[b.y+1].Wrapped = false
		}
		clear(0, b.y)
	case 2:
		clear(0, s.rows)
	case 3:
		b.clearHistory()
	}
}

func (s *Screen) insertLines(n int) {
	s.restrict(s.cols - 1)
	if b := s.buf; b.y >= b.top && b.y <= b.bot {
		b.rotateDown(b.y, b.bot, n, s.cols, s.pen.bg)
		b.x = 0
	}
}

func (s *Screen) deleteLines(n int) {
	s.restrict(s.cols - 1)
	if b := s.buf; b.y >= b.top && b.y <= b.bot {
		b.rotateUp(b.y, b.bot, n, s.cols, s.pen.bg)
		b.x = 0
	}
}

func (s *Screen) eraseChars(n int) {
	s.restrict(s.cols - 1)
	s.line().replace(s.buf.x, s.buf.x+n, s.erased())
}

func (s *Screen) insertChars(n int) {
	s.restrict(s.cols - 1)
	s.line().insert(s.buf.x, n, s.erased())
}

func (s *Screen) deleteChars(n int) {
	s.restrict(s.cols - 1)
	s.line().remove(s.buf.x, n, s.erased())
}

// scrollUp implements SU. Unlike a line feed it discards the lines.
func (s *Screen) scrollUp(n int) {
	s.buf.rotateUp(s.buf.top, s.buf.bot, n, s.cols, s.pen.bg)
}

func (s *Screen) scrollDown(n int) {
	s.buf.rotateDown(s.buf.top, s.buf.bot, n, s.cols, colorDefault)
}

// alignmentTest implements DECALN: fill the screen with 'E'.
func (s *Screen) alignmentTest() {
	s.setCursor(0, 0)
	for _, l := range s.active() {
		l.fill(Cell{R: 'E', FG: s.pen.fg, BG: s.pen.bg, Attr: s.pen.attr, W: 1})
		l.Wrapped = false
	}
}

// --- SGR ---

func (p *pen) underline(style int) {
	p.attr &^= AttrUnderline | underlineMask
	if style == 0 {
		return
	}
	if style < 0 || style > 5 {
		style = 1
	}
	p.attr |= AttrUnderline | uint16(style)<<underlineShift
}

// sgr applies a parsed SGR parameter list. Each parameter carries its
// colon-separated sub-parameters.
func (p *pen) sgr(params []param) {
	if len(params) == 0 {
		*p = defaultPen
		return
	}
	for i := 0; i < len(params); i++ {
		v := params[i].value
		switch {
		case v <= 0:
			*p = defaultPen
		case v == 1:
			p.attr |= AttrBold
		case v == 2:
			p.attr |= AttrFaint
		case v == 3:
			p.attr |= AttrItalic
		case v == 4:
			style := 1
			if len(params[i].sub) > 0 {
				style = params[i].sub[0]
			}
			p.underline(style)
		case v == 5:
			p.attr |= AttrBlink
		case v == 7:
			p.attr |= AttrReverse
		case v == 8:
			p.attr |= AttrInvisible
		case v == 9:
			p.attr |= AttrStrike
		case v == 21:
			p.underline(2)
		case v == 22:
			p.attr &^= AttrBold | AttrFaint
		case v == 23:
			p.attr &^= AttrItalic
		case v == 24:
			p.underline(0)
		case v == 25:
			p.attr &^= AttrBlink
		case v == 27:
			p.attr &^= AttrReverse
		case v == 28:
			p.attr &^= AttrInvisible
		case v == 29:
			p.attr &^= AttrStrike
		case v == 53:
			p.attr |= AttrOverline
		case v == 55:
			p.attr &^= AttrOverline
		case v == 38, v == 48, v == 58:
			color, used, ok := extendedColor(params[i:])
			i += used
			if ok && v == 38 {
				p.fg = color
			} else if ok && v == 48 {
				p.bg = color
			}
		case v == 39:
			p.fg = colorDefault
		case v == 49:
			p.bg = colorDefault
		case v >= 30 && v <= 37:
			p.fg = int32(v - 30)
		case v >= 40 && v <= 47:
			p.bg = int32(v - 40)
		case v >= 90 && v <= 97:
			p.fg = int32(v-90) + 8
		case v >= 100 && v <= 107:
			p.bg = int32(v-100) + 8
		}
	}
}

// extendedColor parses 38;5;n, 38;2;r;g;b and their colon forms (38:5:n,
// 38:2:[space]:r:g:b). used is the number of extra parameters consumed.
func extendedColor(params []param) (color int32, used int, ok bool) {
	channel := func(v int) uint8 { return uint8(max(v, 0) & 0xFF) }
	var v []int
	if sub := params[0].sub; len(sub) > 0 {
		v = append(v, sub...)
		if v[0] == 2 {
			for len(v) < 5 {
				v = append(v, 0)
			}
			v = append(v[:1:1], v[2:]...) // drop the color space
		}
	} else {
		n := 0
		if len(params) > 1 {
			switch params[1].value {
			case 5:
				n = 2
			case 2:
				n = 4
			default:
				n = 1
			}
		}
		used = min(n, len(params)-1)
		for _, q := range params[1 : 1+used] {
			v = append(v, q.value)
		}
	}
	switch {
	case len(v) >= 2 && v[0] == 5:
		return int32(channel(v[1])), used, true
	case len(v) >= 4 && v[0] == 2:
		return packTrueColor(channel(v[1]), channel(v[2]), channel(v[3])), used, true
	}
	return 0, used, false
}
