package termlib

import (
	"bytes"
	"fmt"
	"strconv"
)

// renderLine appends one grid row to buf as ANSI text: SGR state is emitted
// only when it changes between adjacent cells, and wide runes consume their
// continuation cell.
//
// Cells that were never written (R == 0) render as plain default-background
// spaces, ignoring any background/attribute stored in the cell: the stored
// background of such a cell is a snapshot of whatever SGR background happened
// to be active when it was cleared or created, and a resync renders the grid
// verbatim, so honouring it would paint stale coloured blocks (grey ghosting)
// over regions that are visually empty. Cells that actually contain a written
// space (R == ' ') keep their stored background — see the inline comment.
func (s *Screen) renderLine(buf *bytes.Buffer, line Line) {
	// Reset SGR at the start of every row so state never leaks across rows.
	buf.WriteString("\x1b[0m")
	curFG, curBG, curAttr := colorDefault, colorDefault, uint16(0)

	n := s.cols
	if len(line) < n {
		n = len(line)
	}

	// Leave trailing blanks unwritten. Padding every row to full width makes a
	// reflowing terminal treat the padding as content, which inserts empty
	// wrapped rows when narrowed and shifts text sideways when widened again.
	for n > 0 && line[n-1].isBlank() {
		n--
	}

	x := 0
	for x < n {
		cell := line[x]
		fg, bg, attr := cell.FG, cell.BG, cell.Attr
		if cell.R == 0 {
			// Never-written cell: render with the terminal default background
			// instead of the stored one. The stored background of a blank cell
			// is a snapshot of whatever SGR background happened to be active
			// when the cell was cleared or created (defaultCell captures
			// s.bg); in a live stream those regions get repainted, but a
			// resync renders the grid verbatim, so honouring them would paint
			// stale coloured blocks (grey ghosting) over visually empty areas.
			//
			// Written spaces (R == ' ') are deliberately NOT blanked here:
			// TUIs draw status bars, selections and coloured regions with
			// space characters carrying an explicit background, and a real
			// terminal renders those spaces with that background. Dropping it
			// would lose legitimate content in the resync.
			fg, bg, attr = colorDefault, colorDefault, 0
		} else if attr&AttrReverse != 0 {
			// Resolve reverse video here (swap colors) rather than emitting the
			// reverse SGR bit, which not every consumer interprets identically.
			fg, bg = bg, fg
			attr &^= AttrReverse
		}
		if fg != curFG || bg != curBG || attr != curAttr {
			writeSGR(buf, fg, bg, attr)
			curFG, curBG, curAttr = fg, bg, attr
		}
		if cell.R == 0 {
			buf.WriteByte(' ')
		} else {
			buf.WriteRune(cell.R)
		}
		if cell.R != 0 && runeWidth(cell.R) == 2 {
			x += 2 // skip the wide rune's continuation cell
		} else {
			x++
		}
	}
}

// writeSGR emits ESC[0;<codes>m — a full reset followed by the requested state,
// so callers can invoke it on any attribute change without tracking "off" codes.
func writeSGR(buf *bytes.Buffer, fg, bg int32, attr uint16) {
	params := []int{0}
	if attr&AttrBold != 0 {
		params = append(params, 1)
	}
	if attr&AttrFaint != 0 {
		params = append(params, 2)
	}
	if attr&AttrItalic != 0 {
		params = append(params, 3)
	}
	if attr&AttrUnderline != 0 {
		params = append(params, 4)
	}
	if attr&AttrBlink != 0 {
		params = append(params, 5)
	}
	if attr&AttrInvisible != 0 {
		params = append(params, 8)
	}
	if attr&AttrStrike != 0 {
		params = append(params, 9)
	}
	params = appendColor(params, fg, true)
	params = appendColor(params, bg, false)

	buf.WriteString("\x1b[")
	for i, p := range params {
		if i > 0 {
			buf.WriteByte(';')
		}
		buf.WriteString(strconv.Itoa(p))
	}
	buf.WriteByte('m')
}

func appendColor(params []int, c int32, isFG bool) []int {
	switch {
	case c == colorDefault:
		if isFG {
			return append(params, 39)
		}
		return append(params, 49)
	case c >= colorTrueColorBase:
		r := int((c >> 16) & 0xFF)
		g := int((c >> 8) & 0xFF)
		b := int(c & 0xFF)
		if isFG {
			return append(params, 38, 2, r, g, b)
		}
		return append(params, 48, 2, r, g, b)
	case c >= 0 && c <= 255:
		if isFG {
			switch {
			case c < 8:
				return append(params, 30+int(c))
			case c < 16:
				return append(params, 90+int(c-8))
			default:
				return append(params, 38, 5, int(c))
			}
		}
		switch {
		case c < 8:
			return append(params, 40+int(c))
		case c < 16:
			return append(params, 100+int(c-8))
		default:
			return append(params, 48, 5, int(c))
		}
	}
	return params
}

// RenderResync produces the byte stream a reconnecting client should write to a
// freshly reset terminal to reconstruct the full pane: the scrollback history
// first (which scrolls into the client's scrollback region), then the visible
// screen. Because the visible screen is the final `rows` lines written, the
// client's viewport lands on it naturally, and a trailing CUP restores the
// cursor. This replaces replaying the raw byte ring, which diverges from the
// live screen for incremental TUI updates.
func (s *Screen) RenderResync() []byte {
	var buf bytes.Buffer

	// Main-buffer scrollback is only reachable when the main buffer is the
	// active one. While the alternate buffer is active (a full-screen TUI such
	// as claude), the pre-TUI history is not accessible in a real terminal, and
	// emitting it here would land in the alternate buffer (the client is already
	// switched there by the preamble) — stale lines at best, scrollback pollution
	// at worst. Omit it in that case.
	if !s.useAlt {
		for i := range s.scrollback {
			s.renderLine(&buf, s.scrollback[i])
			buf.WriteString("\r\n")
		}
	}

	lines := s.active()
	for y := 0; y < s.rows; y++ {
		s.renderLine(&buf, (*lines)[y])
		if y != s.rows-1 {
			buf.WriteString("\r\n")
		}
	}

	// Cursor is relative to the viewport, which now shows the visible screen.
	fmt.Fprintf(&buf, "\x1b[%d;%dH", s.cy+1, s.cx+1)
	return buf.Bytes()
}

// Render returns just the visible screen as a CUP-positioned snapshot. Useful
// for capture-style inspection; the resync path uses RenderResync instead.
func (s *Screen) Render() []byte {
	var buf bytes.Buffer
	lines := s.active()
	for y := 0; y < s.rows; y++ {
		fmt.Fprintf(&buf, "\x1b[%d;1H", y+1)
		s.renderLine(&buf, (*lines)[y])
		buf.WriteString("\x1b[K")
	}
	fmt.Fprintf(&buf, "\x1b[%d;%dH", s.cy+1, s.cx+1)
	return buf.Bytes()
}

// preamblePriority orders modes so the alternate buffer is established before
// anything that depends on it.
var preamblePriority = []int{47, 1047, 1049, 1048, 1, 6, 7, 25, 1000, 1002, 1003, 1004, 1005, 1006, 1015, 2004, 2026}

// Preamble returns the DECSET sequences that put a fresh terminal into the same
// private-mode state as this screen (alternate buffer, mouse tracking, bracketed
// paste, ...). Sent before a resync so the client starts from the right modes.
func (s *Screen) Preamble() []byte {
	if len(s.modes) == 0 {
		return nil
	}
	emitted := make(map[int]bool, len(s.modes))
	var buf bytes.Buffer
	emit := func(m int) {
		if s.modes[m] && !emitted[m] {
			emitted[m] = true
			fmt.Fprintf(&buf, "\x1b[?%dh", m)
		}
	}
	for _, m := range preamblePriority {
		emit(m)
	}
	for m := range s.modes {
		emit(m)
	}
	return buf.Bytes()
}

// isBlank reports whether the cell looks the same as one never written.
func (c Cell) isBlank() bool {
	return c.R == 0 || (c.R == ' ' && c.BG == colorDefault && c.Attr == 0)
}
