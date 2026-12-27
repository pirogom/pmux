package termlib

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
)

// RenderResync produces the byte stream that puts a freshly reset client
// terminal into the same state as this screen: both buffers, history, cursor,
// saved cursor, scroll region, modes and SGR state. Output that follows it must
// continue exactly as on a client that has been attached all along.
func (s *Screen) RenderResync() []byte {
	var buf bytes.Buffer
	s.renderLines(&buf, s.main)
	if s.buf == s.alt {
		// The program returns to the main buffer when it exits, usually
		// without redrawing it: it must be there already.
		s.renderSaved(&buf, s.main)
		// Shrinking keeps the main buffer's cursor row on screen, even while
		// the alternate buffer is shown.
		fmt.Fprintf(&buf, "\x1b[%d;%dH", s.main.y+1, min(s.main.x, s.cols-1)+1)
		buf.WriteString("\x1b[0m\x1b[?1047h\x1b[H")
		s.renderLines(&buf, s.alt)
	}
	s.renderSaved(&buf, s.buf)
	s.renderModes(&buf)
	s.renderCursor(&buf)
	if s.insert {
		buf.WriteString("\x1b[4h")
	}
	if s.link != 0 {
		s.writeLink(&buf, s.link)
	}
	return buf.Bytes()
}

// renderLines writes the history and visible rows of a buffer. The last `rows`
// lines fill the viewport, so everything before them scrolls into history.
func (s *Screen) renderLines(buf *bytes.Buffer, b *buffer) {
	lines := b.lines[:b.base+s.rows]
	soft := false
	for i, l := range lines {
		end := s.renderLine(buf, l, soft)
		if i == len(lines)-1 {
			break
		}
		// Let a wrapped row wrap by itself, so the client knows the two belong
		// together when it is resized or text is copied.
		next := lines[i+1]
		soft = next.Wrapped && next.hasContent(0) && next.width(0) > 0 && end+next.width(0) > s.cols &&
			(end == s.cols || next.Cells[0].BG == l.Cells[end].BG) // wrapping paints the gap
		if !soft {
			// Reset first: the line feed may scroll, and the new row is
			// painted with the current background.
			buf.WriteString("\x1b[0m\r\n")
		}
	}
	buf.WriteString("\x1b[0m")
}

// renderLine writes one row and returns the column the cursor ends at. The row
// is known to be blank on the client, so blank cells are skipped, not padded:
// padding would count as content when the client rewraps lines. soft means the
// cursor is still at the end of the previous row and the first character wraps.
func (s *Screen) renderLine(buf *bytes.Buffer, l *Line, soft bool) int {
	cells := l.Cells[:min(len(l.Cells), s.cols)]
	cur := defaultPen
	if soft {
		cur = pen{attr: ^uint16(0)} // unknown: set explicitly
	}
	setPen := func(p pen) {
		if p != cur {
			writeSGR(buf, p)
			cur = p
		}
	}

	var link uint16
	setLink := func(id uint16) {
		if id != link {
			s.writeLink(buf, id)
			link = id
		}
	}
	defer setLink(0)

	x := 0
	for x < len(cells) {
		c := cells[x]
		if x+int(c.W) > s.cols {
			c = blankCell(c.BG) // half a character left by shrinking; it would wrap
		}
		if c.R != 0 {
			setPen(pen{c.FG, c.BG, c.Attr})
			setLink(c.Link)
			if c.W == 0 {
				// A stray combining mark: any sequence keeps it from joining.
				writeSGR(buf, cur)
			}
			buf.WriteString(s.text(c.R))
			x += max(int(c.W), 1)
			if soft {
				soft = false
				if c.BG != colorDefault {
					// Wrapping may have scrolled in a row painted with this
					// character's background.
					setPen(defaultPen)
					if x < s.cols {
						buf.WriteString("\x1b[K")
					}
				}
			}
			continue
		}
		run := x + 1
		for run < len(cells) && cells[run].R == 0 && cells[run].BG == c.BG {
			run++
		}
		n := run - x
		if c.BG != colorDefault {
			setPen(pen{fg: colorDefault, bg: c.BG})
			fmt.Fprintf(buf, "\x1b[%dX", n)
		}
		if run == len(cells) {
			return x
		}
		fmt.Fprintf(buf, "\x1b[%dC", n)
		x = run
	}
	return x
}

// renderSaved restores a buffer's scroll region and saved cursor. It leaves the
// cursor and SGR state changed.
func (s *Screen) renderSaved(buf *bytes.Buffer, b *buffer) {
	if b.top != 0 || b.bot != s.rows-1 {
		fmt.Fprintf(buf, "\x1b[%d;%dr", b.top+1, b.bot+1)
	}
	if b.saved == (savedCursor{pen: defaultPen}) {
		return
	}
	y := min(max(b.saved.y-b.base, 0), s.rows-1)
	fmt.Fprintf(buf, "\x1b[%d;%dH", y+1, min(b.saved.x, s.cols-1)+1)
	writeSGR(buf, b.saved.pen)
	buf.WriteString("\x1b7")
}

func (s *Screen) renderModes(buf *bytes.Buffer) {
	for i, on := range s.graphics {
		if on {
			buf.WriteString("\x1b" + string("()*+"[i]) + "0")
		}
	}
	if s.charset != 0 {
		buf.WriteString([]string{"\x0f", "\x0e", "\x1bn", "\x1bo"}[s.charset])
	}
	if s.appKeypad {
		buf.WriteString("\x1b=")
	}
	if s.cursorStyle != 0 {
		fmt.Fprintf(buf, "\x1b[%d q", s.cursorStyle)
	}
	if s.origin {
		buf.WriteString("\x1b[?6h")
	}
	if s.noWrap {
		buf.WriteString("\x1b[?7l")
	}
	if s.cursorHidden {
		buf.WriteString("\x1b[?25l")
	}
	modes := s.ActiveModes()
	sort.Ints(modes)
	for _, m := range modes {
		fmt.Fprintf(buf, "\x1b[?%dh", m)
	}
	if s.title != "" {
		buf.WriteString("\x1b]2;" + s.title + "\x07")
	}
}

// renderCursor places the cursor and restores the SGR state. A pending autowrap
// can only be recreated by writing the last column again.
func (s *Screen) renderCursor(buf *bytes.Buffer) {
	b := s.buf
	y := b.y
	if s.origin {
		y -= b.top
	}
	x := min(b.x, s.cols-1)
	if b.x == s.cols {
		cells := s.line().Cells
		if cells[x].W == 0 && x > 0 {
			x--
		}
		if c := cells[x]; c.R != 0 && x+int(c.W) == s.cols && !s.graphics[s.charset] {
			fmt.Fprintf(buf, "\x1b[%d;%dH", y+1, x+1)
			writeSGR(buf, pen{c.FG, c.BG, c.Attr})
			s.writeLink(buf, c.Link)
			buf.WriteString(s.text(c.R))
			s.writeLink(buf, 0)
			writeSGR(buf, s.pen)
			return
		}
		x = s.cols - 1
	}
	fmt.Fprintf(buf, "\x1b[%d;%dH", y+1, x+1)
	writeSGR(buf, s.pen)
}

func (s *Screen) writeLink(buf *bytes.Buffer, id uint16) {
	link := ";"
	if id != 0 {
		link = s.links[id-1]
	}
	buf.WriteString("\x1b]8;" + link + "\x1b\\")
}

// writeSGR emits a full reset followed by the requested state, so callers need
// not track "off" codes.
func writeSGR(buf *bytes.Buffer, p pen) {
	buf.WriteString("\x1b[0")
	for i, code := range []string{"1", "2", "3", "", "5", "7", "8", "9", "53"} {
		if code != "" && p.attr&(1<<i) != 0 {
			buf.WriteString(";" + code)
		}
	}
	if p.attr&AttrUnderline != 0 {
		buf.WriteString(";4")
		if style := p.attr & underlineMask >> underlineShift; style > 1 {
			buf.WriteString(":" + strconv.Itoa(int(style)))
		}
	}
	writeColor(buf, p.fg, 30)
	writeColor(buf, p.bg, 40)
	buf.WriteByte('m')
}

// writeColor appends a color; base is 30 for foreground and 40 for background.
func writeColor(buf *bytes.Buffer, c int32, base int) {
	switch {
	case c >= colorTrueColorBase:
		fmt.Fprintf(buf, ";%d;2;%d;%d;%d", base+8, c>>16&0xFF, c>>8&0xFF, c&0xFF)
	case c >= 16:
		fmt.Fprintf(buf, ";%d;5;%d", base+8, c)
	case c >= 8:
		fmt.Fprintf(buf, ";%d", base+60+int(c)-8)
	case c >= 0:
		fmt.Fprintf(buf, ";%d", base+int(c))
	}
}
