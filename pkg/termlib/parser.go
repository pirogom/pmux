package termlib

import "unicode/utf8"

// parseState is the parser's position in the VT state machine.
type parseState int

const (
	stGround     parseState = iota
	stEscape                // after ESC
	stCSI                   // after ESC [
	stOSC                   // after ESC ] ... terminated by BEL or ESC \
	stDCS                   // after ESC P ... terminated by ESC \
	stCharset               // after ESC ( ) * + (consume one designator byte)
	stSelectGrid            // after ESC # (e.g. #8 DECALN)
)

// Bounds on unbounded growth of CSI accumulation buffers. A malformed or
// hostile stream that never sends a CSI final byte must not be able to grow
// the parser's slices without limit (the daemon feeds every pane's output
// through this parser).
const (
	maxCSIParams   = 256
	maxCSIIntermed = 16
	maxCSIPrivate  = 4
	// maxCSIParmValue clamps a single parameter so a long digit run cannot
	// overflow int.
	maxCSIParmValue = 1_000_000
)

// Parser incrementally feeds a raw byte stream into a Screen. It implements
// io.Writer and is safe to call with arbitrarily chunked input: multi-byte
// UTF-8 runes and escape sequences split across chunk boundaries are handled.
type Parser struct {
	// bells counts BEL characters seen as terminal bells (not as OSC string
	// terminators).
	bells int

	s     *Screen
	state parseState

	// CSI accumulation.
	csiPrivate  []byte // ?, <, =, >
	csiParams   []int  // completed parameters (-1 = empty)
	csiCur      int    // parameter being built (-1 = empty/not started)
	csiSawParam bool   // any digit or ';' seen in the parameter region
	csiInter    []byte // intermediate bytes (0x20-0x2F)

	// OSC/DCS string accumulation (content is ignored, but must be consumed so
	// it is never mistaken for printable text).
	strBuf      []byte
	escInString bool // saw the ESC of a possible ST (ESC \) inside a string

	// Incremental UTF-8 decoding for the ground state.
	utf8Buf  [4]byte
	utf8N    int
	utf8Need int
}

// NewParser creates a parser bound to the given screen.
func NewParser(s *Screen) *Parser {
	return &Parser{s: s, csiCur: -1}
}

// Write implements io.Writer, feeding data into the screen model.
func (p *Parser) Write(data []byte) (int, error) {
	for i := 0; i < len(data); {
		// Fast path: in the ground state with no partial UTF-8 sequence
		// pending, a run of printable ASCII goes straight to the screen,
		// skipping the per-byte state-machine dispatch. Plain text is the
		// dominant case for shell output, and this keeps feeding the shadow
		// screen (which runs under pane.mu in the read loop) cheap.
		if p.state == stGround && p.utf8N == 0 {
			start := i
			for i < len(data) && data[i] >= 0x20 && data[i] < 0x7f {
				i++
			}
			for j := start; j < i; j++ {
				p.s.PutRune(rune(data[j]))
			}
			if i < len(data) {
				p.step(data[i])
				i++
			}
			continue
		}
		p.step(data[i])
		i++
	}
	return len(data), nil
}

func (p *Parser) step(b byte) {
	switch p.state {
	case stGround:
		p.ground(b)
	case stEscape:
		p.escape(b)
	case stCSI:
		p.csi(b)
	case stOSC, stDCS:
		p.stringState(b)
	case stCharset:
		// Charset designator: consume the single following byte and ignore.
		p.state = stGround
	case stSelectGrid:
		p.selectGrid(b)
	}
}

// flushUTF8 discards any partial multi-byte sequence (e.g. when an ESC arrives
// mid-rune, which is malformed but must not corrupt the stream).
func (p *Parser) flushUTF8() { p.utf8N = 0; p.utf8Need = 0 }

func (p *Parser) ground(b byte) {
	switch {
	case b == 0x1b: // ESC
		p.flushUTF8()
		p.state = stEscape
	case b == '\r':
		p.flushUTF8()
		p.s.carriageReturn()
	case b == '\n' || b == 0x0b || b == 0x0c: // LF, VT, FF
		p.flushUTF8()
		p.s.lineFeed()
	case b == '\b': // BS
		p.flushUTF8()
		p.s.backspace()
	case b == '\t': // HT
		p.flushUTF8()
		p.s.tab()
	case b == 0x07: // BEL
		p.bells++
		p.flushUTF8()
	case b < 0x20 || b == 0x7f:
		// Other C0 controls: ignore.
		p.flushUTF8()
	case b < 0x80:
		p.flushUTF8()
		p.s.PutRune(rune(b))
	case b >= 0xc0: // UTF-8 lead byte
		need := 0
		switch {
		case b&0xe0 == 0xc0:
			need = 2
		case b&0xf0 == 0xe0:
			need = 3
		case b&0xf8 == 0xf0:
			need = 4
		default:
			need = 1 // invalid lead byte: treat as a single (ignored) byte
		}
		p.utf8Buf[0] = b
		p.utf8N = 1
		p.utf8Need = need
		if p.utf8N >= p.utf8Need {
			p.decodeUTF8()
		}
	case b >= 0x80: // UTF-8 continuation byte
		if p.utf8N > 0 && p.utf8N < p.utf8Need {
			p.utf8Buf[p.utf8N] = b
			p.utf8N++
			if p.utf8N >= p.utf8Need {
				p.decodeUTF8()
			}
		}
		// A continuation byte with no active sequence is invalid: ignore.
	}
}

func (p *Parser) decodeUTF8() {
	r, _ := utf8.DecodeRune(p.utf8Buf[:p.utf8N])
	if r != utf8.RuneError {
		p.s.PutRune(r)
	}
	p.utf8N = 0
	p.utf8Need = 0
}

func (p *Parser) escape(b byte) {
	p.state = stGround
	switch b {
	case '[':
		p.state = stCSI
		p.csiPrivate = p.csiPrivate[:0]
		p.csiParams = p.csiParams[:0]
		p.csiInter = p.csiInter[:0]
		p.csiCur = -1
		p.csiSawParam = false
	case ']':
		p.state = stOSC
		p.strBuf = p.strBuf[:0]
	case 'P':
		p.state = stDCS
		p.strBuf = p.strBuf[:0]
	case '(', ')', '*', '+':
		p.state = stCharset
	case '#':
		p.state = stSelectGrid
	case '7':
		p.s.SaveCursor()
	case '8':
		p.s.RestoreCursor()
	case 'D':
		p.s.lineFeed()
	case 'M':
		p.s.reverseIndex()
	case 'E':
		p.s.carriageReturn()
		p.s.lineFeed()
	case 'c':
		p.s.hardReset()
	case '=', '>':
		// Application / numeric keypad: no visible effect on the grid.
	case '\\':
		// String terminator (ST): already handled by string states.
	}
}

func (p *Parser) selectGrid(b byte) {
	p.state = stGround
	if b == '8' {
		// DECALN: fill screen with 'E'.
		for y := 0; y < p.s.rows; y++ {
			line := (*p.s.active())[y]
			for x := 0; x < p.s.cols; x++ {
				line[x] = Cell{R: 'E', FG: p.s.fg, BG: p.s.bg, Attr: p.s.attr}
			}
		}
	}
}

func (p *Parser) stringState(b byte) {
	// OSC/DCS strings end with BEL (0x07) or ST (ESC \). Content is discarded;
	// it only matters that these bytes are consumed and never rendered.
	if p.escInString {
		p.escInString = false
		if b == '\\' {
			p.state = stGround // ST: clean termination
			return
		}
		// ESC followed by anything else: the string ends here and the byte
		// begins a new sequence, so reprocess it in the ground state.
		p.state = stGround
		p.step(b)
		return
	}
	switch b {
	case 0x07: // BEL terminates the string
		p.state = stGround
	case 0x1b: // possible ST (ESC \): wait for the next byte
		p.escInString = true
	default:
		if len(p.strBuf) < 4096 {
			p.strBuf = append(p.strBuf, b)
		}
	}
}

func (p *Parser) csi(b byte) {
	switch {
	case b >= 0x40 && b <= 0x7e: // final byte
		p.dispatchCSI(b)
		p.state = stGround
	case b >= 0x30 && b <= 0x39: // digit
		if p.csiCur < 0 {
			p.csiCur = 0
		}
		// Saturate instead of overflowing int on pathologically long digit
		// runs; screen operations clamp oversized parameters anyway.
		if p.csiCur < maxCSIParmValue {
			p.csiCur = p.csiCur*10 + int(b-'0')
		}
		p.csiSawParam = true
	case b == ';':
		if len(p.csiParams) >= maxCSIParams {
			p.state = stGround // sequence too long: treat as invalid, abort
			return
		}
		p.csiParams = append(p.csiParams, p.csiCur)
		p.csiCur = -1
		p.csiSawParam = true
	case b == '?' || b == '>' || b == '=' || b == '<':
		if len(p.csiPrivate) >= maxCSIPrivate {
			p.state = stGround
			return
		}
		p.csiPrivate = append(p.csiPrivate, b)
	case b >= 0x20 && b <= 0x2f: // intermediate
		if len(p.csiInter) >= maxCSIIntermed {
			p.state = stGround
			return
		}
		p.csiInter = append(p.csiInter, b)
	default:
		p.state = stGround // invalid byte: abort the sequence
	}
}

// csiParamsFinal returns the fully accumulated parameter list.
func (p *Parser) csiParamsFinal() []int {
	if !p.csiSawParam {
		return nil
	}
	out := make([]int, 0, len(p.csiParams)+1)
	out = append(out, p.csiParams...)
	out = append(out, p.csiCur)
	return out
}

// csiParam returns the i-th parameter or def when absent/empty.
func csiParam(params []int, i, def int) int {
	if i >= len(params) {
		return def
	}
	if params[i] < 0 {
		return def
	}
	return params[i]
}

func (p *Parser) dispatchCSI(final byte) {
	params := p.csiParamsFinal()
	private := len(p.csiPrivate) > 0 && p.csiPrivate[0] == '?'

	switch final {
	case 'A': // CUU cursor up
		p.s.MoveCursor(0, -csiParam(params, 0, 1))
	case 'B', 'e': // CUD / VPR cursor down
		p.s.MoveCursor(0, csiParam(params, 0, 1))
	case 'C', 'a': // CUF / HPR cursor forward
		p.s.MoveCursor(csiParam(params, 0, 1), 0)
	case 'D': // CUB cursor back
		p.s.MoveCursor(-csiParam(params, 0, 1), 0)
	case 'E': // CNL next line
		p.s.carriageReturn()
		p.s.MoveCursor(0, csiParam(params, 0, 1))
	case 'F': // CPL previous line
		p.s.carriageReturn()
		p.s.MoveCursor(0, -csiParam(params, 0, 1))
	case 'G', '`': // CHA column absolute
		p.s.SetCursor(csiParam(params, 0, 1)-1, p.s.cy)
	case 'd': // VPA row absolute
		p.s.SetCursor(p.s.cx, csiParam(params, 0, 1)-1)
	case 'H', 'f': // CUP cursor position
		p.s.SetCursor(csiParam(params, 1, 1)-1, csiParam(params, 0, 1)-1)
	case 'J': // ED erase display
		p.s.EraseDisplay(csiParam(params, 0, 0))
	case 'K': // EL erase line
		p.s.EraseLine(csiParam(params, 0, 0))
	case 'L': // IL insert lines
		p.s.InsertLines(csiParam(params, 0, 1))
	case 'M': // DL delete lines
		p.s.DeleteLines(csiParam(params, 0, 1))
	case 'P': // DCH delete characters
		p.s.DeleteChars(csiParam(params, 0, 1))
	case '@': // ICH insert characters
		p.s.InsertChars(csiParam(params, 0, 1))
	case 'X': // ECH erase characters
		p.s.EraseChars(csiParam(params, 0, 1))
	case 'S': // SU scroll up
		p.s.scrollUp(csiParam(params, 0, 1))
	case 'T': // SD scroll down
		p.s.scrollDown(csiParam(params, 0, 1))
	case 'm': // SGR
		p.s.SetSGR(params)
	case 'r': // DECSTBM set scroll region
		p.s.SetScrollRegion(csiParam(params, 0, 1), csiParam(params, 1, p.s.rows))
	case 's', 'u': // SCO save/restore cursor
		if final == 's' {
			p.s.SaveCursor()
		} else {
			p.s.RestoreCursor()
		}
	case 'h', 'l':
		if private {
			p.setResetMode(final == 'h', params)
		}
		// Non-private mode set/reset: ignore.
	case 'n': // DSR device status report: the ConPTY owns real I/O; the shadow
		// model does not answer. Ignored.
	case 'c': // DA device attributes: ignored.
	case 't': // window manipulation: ignored.
	case 'g': // tab clear: ignored.
	case 'p': // soft/hard reset via DECSTR: minimal handling.
		if len(params) > 0 && params[0] == 1 {
			p.s.hardReset()
		}
	}
}

// setResetMode handles DECSET (?h) / DECRST (?l) for the modes that affect the
// grid or the attach preamble.
func (p *Parser) setResetMode(set bool, params []int) {
	for i := 0; i < len(params); i++ {
		m := params[i]
		if m < 0 {
			continue
		}
		switch m {
		case 6: // DECOM origin mode
			p.s.originMode = set
			p.s.setMode(m, set)
		case 7: // DECAWM autowrap
			p.s.setMode(m, set)
		case 25: // cursor visibility
			p.s.setMode(m, set)
		case 47, 1047: // alternate buffer (no clear)
			p.s.setMode(m, set)
			p.s.setAltBuffer(set, false)
		case 1048: // save/restore cursor
			p.s.setMode(m, set)
			if set {
				p.s.SaveCursor()
			} else {
				p.s.RestoreCursor()
			}
		case 1049: // alternate buffer with clear + cursor save
			p.s.setMode(m, set)
			p.s.setMode(1048, set)
			p.s.setMode(47, set)
			if set {
				p.s.SaveCursor()
				p.s.setAltBuffer(true, true)
			} else {
				p.s.setAltBuffer(false, false)
				p.s.RestoreCursor()
			}
		case 2026: // synchronized output: tracked for the preamble only.
			p.s.setMode(m, set)
		default:
			// Mouse (1000/1002/1003/1006/1015), bracketed paste (2004),
			// etc.: tracked so the attach preamble can re-emit them.
			p.s.setMode(m, set)
		}
	}
}

// Bells returns how many terminal bells have been parsed so far.
func (p *Parser) Bells() int { return p.bells }
