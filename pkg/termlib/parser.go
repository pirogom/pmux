package termlib

import (
	"fmt"
	"unicode/utf8"
)

// parseState is the parser's position in the VT state machine.
type parseState int

const (
	stGround parseState = iota
	stEscape            // after ESC, collecting intermediates
	stCSI               // after ESC [
	stIgnore            // malformed CSI: consume up to its final byte
	stOSC               // after ESC ], terminated by BEL or ESC \
	stString            // DCS, SOS, PM, APC: terminated by ESC \
)

// Bounds on the accumulation buffers: a stream that never ends its sequence
// must not grow them without limit (the daemon feeds every pane's output
// through this parser).
const (
	maxCSIParams = 256
	maxInter     = 16
	maxOSC       = 4096
	// maxCSIParmValue clamps a single parameter so a long digit run cannot
	// overflow int.
	maxCSIParmValue = 1_000_000
)

// param is one CSI parameter with its colon-separated sub-parameters. Values
// are -1 when omitted.
type param struct {
	value int
	sub   []int
}

// Parser incrementally feeds a raw byte stream into a Screen. It implements
// io.Writer and is safe to call with arbitrarily chunked input: multi-byte
// UTF-8 runes and escape sequences split across chunk boundaries are handled.
type Parser struct {
	// bells counts BEL characters seen as terminal bells (not as OSC string
	// terminators).
	bells int

	s     *Screen
	state parseState

	prefix byte   // private marker (? < = >) of a CSI, 0 if none
	inter  []byte // intermediate bytes (0x20-0x2F)
	params []param
	osc    []byte
	raw    []byte // bytes of the unfinished sequence, for Resync

	// Incremental UTF-8 decoding for the ground state.
	utf8Buf  [4]byte
	utf8N    int
	utf8Need int
}

// NewParser creates a parser bound to the given screen.
func NewParser(s *Screen) *Parser {
	return &Parser{s: s}
}

// Bells returns how many terminal bells have been parsed so far.
func (p *Parser) Bells() int { return p.bells }

// Resync renders the screen (see Screen.RenderResync), followed by the start of
// a sequence the program has not finished writing. Without it a client that
// attaches at that moment shows the rest of the sequence as text.
func (p *Parser) Resync() []byte {
	out := p.s.RenderResync()
	if p.state != stGround {
		return append(out, p.raw...)
	}
	return append(out, p.utf8Buf[:p.utf8N]...)
}

// ResizeSequence returns what a resized xterm.js terminal must receive for its
// cursor to match the screen after Screen.Resize reported a moved cursor.
// Inside an unfinished sequence it cancels that one and starts it again.
func (p *Parser) ResizeSequence() []byte {
	x, y := p.s.Cursor()
	move := fmt.Sprintf("\x1b[%d;%dH", y+1, x+1)
	if p.state != stGround {
		return append([]byte("\x18"+move), p.raw...) // CAN
	}
	return append([]byte(move), p.utf8Buf[:p.utf8N]...)
}

// ClearHistory drops the scrollback and returns what makes xterm.js do the same.
// While a sequence is unfinished it does nothing and returns nil.
func (p *Parser) ClearHistory() []byte {
	if p.state != stGround || p.utf8N > 0 {
		return nil
	}
	seq := []byte("\x1b[3J")
	_, _ = p.Write(seq)
	return seq
}

// Write implements io.Writer, feeding data into the screen model.
func (p *Parser) Write(data []byte) (int, error) {
	for i := 0; i < len(data); {
		// Fast path: a run of printable ASCII skips the per-byte dispatch.
		// Plain text dominates shell output, and this runs under pane.mu.
		if p.state == stGround && p.utf8N == 0 {
			for i < len(data) && data[i] >= 0x20 && data[i] < 0x7f {
				p.s.print(rune(data[i]))
				i++
			}
			if i == len(data) {
				break
			}
		}
		p.step(data[i])
		i++
	}
	return len(data), nil
}

func (p *Parser) step(b byte) {
	if b == 0x1b {
		p.raw = p.raw[:0]
	}
	// Controls inside a sequence have been executed already. Cutting a long
	// string short is harmless: only its beginning matters.
	if (b == 0x1b || (p.state != stGround && b >= 0x20)) && len(p.raw) < maxOSC {
		p.raw = append(p.raw, b)
	}
	// ESC starts a new sequence and CAN/SUB cancel one, from any state. The ESC
	// that ends a string is followed by '\', which does nothing on its own.
	switch b {
	case 0x1b:
		p.endOSC()
		p.utf8N = 0
		p.state = stEscape
		p.inter = p.inter[:0]
		return
	case 0x18, 0x1a:
		p.s.joinWidth = 0
		p.utf8N = 0
		p.state = stGround
		return
	}

	switch p.state {
	case stGround:
		p.ground(b)
	case stEscape:
		p.escape(b)
	case stCSI:
		p.csi(b)
	case stIgnore:
		if b < 0x20 {
			p.control(b)
		} else if b >= 0x40 && b <= 0x7e {
			p.s.joinWidth = 0
			p.state = stGround
		}
	case stOSC:
		if b == 0x07 {
			p.endOSC()
			p.state = stGround
		} else if b >= 0x20 && len(p.osc) <= maxOSC {
			p.osc = append(p.osc, b)
		}
	case stString:
		// Content is discarded.
	}
}

// control executes a C0 control character, which is valid inside sequences.
func (p *Parser) control(b byte) {
	p.s.joinWidth = 0
	switch b {
	case '\r':
		p.s.carriageReturn()
	case '\n', 0x0b, 0x0c: // LF, VT, FF
		p.s.lineFeed()
	case '\b':
		p.s.backspace()
	case '\t':
		p.s.tab(1)
	case 0x07:
		p.bells++
	case 0x0e: // SO
		p.s.charset = 1
	case 0x0f: // SI
		p.s.charset = 0
	}
}

func (p *Parser) ground(b byte) {
	switch {
	case b < 0x20:
		p.utf8N = 0
		p.control(b)
	case b == 0x7f:
		p.utf8N = 0
	case b < 0x80:
		p.utf8N = 0
		p.s.print(rune(b))
	case b >= 0xc0: // UTF-8 lead byte
		p.utf8Buf[0] = b
		p.utf8N = 1
		switch {
		case b&0xe0 == 0xc0:
			p.utf8Need = 2
		case b&0xf0 == 0xe0:
			p.utf8Need = 3
		case b&0xf8 == 0xf0:
			p.utf8Need = 4
		default:
			p.utf8N = 0 // invalid lead byte: ignore
		}
	case p.utf8N > 0: // UTF-8 continuation byte
		p.utf8Buf[p.utf8N] = b
		p.utf8N++
		if p.utf8N == p.utf8Need {
			r, size := utf8.DecodeRune(p.utf8Buf[:p.utf8N])
			p.utf8N = 0
			if size > 1 && !(r >= 0x80 && r < 0xa0) {
				p.s.print(r)
			}
		}
	}
}

func (p *Parser) escape(b byte) {
	switch {
	case b < 0x20:
		p.control(b)
		return
	case b < 0x30: // intermediate
		if len(p.inter) < maxInter {
			p.inter = append(p.inter, b)
		}
		return
	case b >= 0x7f:
		return
	}
	p.state = stGround
	if b != '[' || len(p.inter) > 0 {
		p.s.joinWidth = 0 // a CSI may still repeat the character
	}
	if len(p.inter) > 0 {
		p.escapeInter(p.inter[0], b)
		return
	}
	switch b {
	case '[':
		p.state = stCSI
		p.prefix = 0
		p.params = p.params[:0]
	case ']':
		p.state = stOSC
		p.osc = p.osc[:0]
	case 'P', 'X', '^', '_': // DCS, SOS, PM, APC
		p.state = stString
	case '7':
		p.s.saveCursor()
	case '8':
		p.s.restoreCursor()
	case 'D':
		p.s.index()
	case 'E':
		p.s.carriageReturn()
		p.s.index()
	case 'M':
		p.s.reverseIndex()
	case 'c':
		p.s.hardReset()
	case '=':
		p.s.appKeypad = true
	case '>':
		p.s.appKeypad = false
	case 'n':
		p.s.charset = 2
	case 'o':
		p.s.charset = 3
	}
}

func (p *Parser) escapeInter(inter, final byte) {
	switch inter {
	case '#':
		if final == '8' {
			p.s.alignmentTest()
		}
	case '(', ')', '*', '+': // designate G0..G3
		p.s.graphics[inter-'('] = final == '0'
	}
}

// endOSC applies a finished OSC string: the window title or a hyperlink.
func (p *Parser) endOSC() {
	if p.state != stOSC || len(p.osc) > maxOSC || len(p.osc) < 2 || p.osc[1] != ';' || !utf8.Valid(p.osc) {
		return
	}
	switch p.osc[0] {
	case '0', '2':
		p.s.title = string(p.osc[2:])
	case '8':
		p.s.setLink(string(p.osc[2:]))
	}
}

func (p *Parser) csi(b byte) {
	switch {
	case b < 0x20:
		p.control(b)
	case b < 0x30: // intermediate
		if len(p.inter) >= maxInter {
			p.state = stIgnore
			return
		}
		p.inter = append(p.inter, b)
	case b < 0x40:
		if len(p.inter) > 0 {
			p.state = stIgnore
			return
		}
		p.csiParam(b)
	case b <= 0x7e:
		p.state = stGround
		p.dispatchCSI(b)
	}
}

func (p *Parser) csiParam(b byte) {
	if b >= '<' { // private marker, only valid as the first byte
		if len(p.params) > 0 || p.prefix != 0 {
			p.state = stIgnore
			return
		}
		p.prefix = b
		return
	}
	if len(p.params) == 0 {
		p.params = append(p.params, param{value: -1})
	}
	last := &p.params[len(p.params)-1]
	switch b {
	case ';':
		if len(p.params) >= maxCSIParams {
			p.state = stIgnore
			return
		}
		p.params = append(p.params, param{value: -1})
	case ':':
		if len(last.sub) >= maxInter {
			p.state = stIgnore
			return
		}
		last.sub = append(last.sub, -1)
	default:
		v := &last.value
		if n := len(last.sub); n > 0 {
			v = &last.sub[n-1]
		}
		// Saturate on pathologically long digit runs.
		if *v < maxCSIParmValue {
			*v = max(*v, 0)*10 + int(b-'0')
		}
	}
}

// arg returns the i-th parameter, or def when it is absent, empty or zero.
func (p *Parser) arg(i, def int) int {
	if i >= len(p.params) || p.params[i].value <= 0 {
		return def
	}
	return p.params[i].value
}

func (p *Parser) dispatchCSI(final byte) {
	s := p.s
	joinWidth := s.joinWidth
	s.joinWidth = 0

	// Sequences with a private marker or intermediates share final bytes with
	// unrelated ones: CSI > 4 ; 2 m sets a keyboard mode, CSI < u pops one.
	if len(p.inter) > 0 {
		switch {
		case p.prefix != 0:
		case p.inter[0] == '!' && final == 'p':
			s.softReset()
		case p.inter[0] == ' ' && final == 'q':
			s.cursorStyle = 1
			if len(p.params) > 0 {
				s.cursorStyle = p.arg(0, 0)
			}
		}
		return
	}
	switch p.prefix {
	case 0:
	case '?':
		switch final {
		case 'h', 'l':
			for i := range p.params {
				p.privateMode(p.arg(i, 0), final == 'h')
			}
		case 'J':
			s.eraseDisplay(p.arg(0, 0))
		case 'K':
			s.eraseLine(p.arg(0, 0))
		}
		return
	default:
		return
	}

	n := p.arg(0, 1)
	switch final {
	case 'A':
		s.cursorUp(n)
	case 'B':
		s.cursorDown(n)
	case 'C', 'a':
		s.moveCursor(n, 0)
	case 'D':
		s.moveCursor(-n, 0)
	case 'e':
		s.moveCursor(0, n)
	case 'E':
		s.cursorDown(n)
		s.carriageReturn()
	case 'F':
		s.cursorUp(n)
		s.carriageReturn()
	case 'G', '`':
		s.setCursor(n-1, s.buf.y)
	case 'd':
		s.setCursor(s.buf.x, n-1)
	case 'H', 'f':
		s.setCursor(p.arg(1, 1)-1, n-1)
	case 'I':
		s.tab(n)
	case 'Z':
		s.backTab(n)
	case 'J':
		s.eraseDisplay(p.arg(0, 0))
	case 'K':
		s.eraseLine(p.arg(0, 0))
	case 'L':
		s.insertLines(n)
	case 'M':
		s.deleteLines(n)
	case 'P':
		s.deleteChars(n)
	case '@':
		s.insertChars(n)
	case 'X':
		s.eraseChars(n)
	case 'S':
		s.scrollUp(n)
	case 'T':
		s.scrollDown(n)
	case 'b':
		s.joinWidth = joinWidth
		s.repeat(n)
		s.joinWidth = 0
	case 'm':
		s.pen.sgr(p.params)
	case 'r':
		s.setScrollRegion(n, p.arg(1, 0))
	case 's':
		s.saveCursor()
	case 'u':
		s.restoreCursor()
	case 'h', 'l':
		for i := range p.params {
			if p.arg(i, 0) == 4 {
				s.insert = final == 'h'
			}
		}
	}
}

// privateMode handles DECSET (?h) / DECRST (?l).
func (p *Parser) privateMode(m int, set bool) {
	s := p.s
	switch m {
	case 0:
	case 6:
		s.origin = set
		s.setCursor(0, 0)
	case 7:
		s.noWrap = !set
	case 25:
		s.cursorHidden = !set
	case 66:
		s.appKeypad = set
	case 47, 1047:
		s.useAlt(set)
	case 1048:
		if set {
			s.saveCursor()
		} else {
			s.restoreCursor()
		}
	case 1049:
		if set {
			s.saveCursor()
			s.useAlt(true)
		} else {
			s.useAlt(false)
			s.restoreCursor()
		}
	default:
		// Mouse, bracketed paste, synchronized output, etc.
		s.setMode(m, set)
	}
}
