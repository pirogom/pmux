package termlib

// The buffer model below deliberately mirrors xterm.js (Buffer, BufferLine,
// BufferReflow and BufferService.scroll). The client renders with xterm.js and
// the bundled ConPTY host never repaints on resize, so any difference between
// the two models survives on screen after a resync.

// Line is one row of cells.
type Line struct {
	Cells []Cell
	// Wrapped marks a row that continues the previous one (autowrap).
	Wrapped bool
}

func newLine(cols int, bg int32) *Line {
	l := &Line{Cells: make([]Cell, cols)}
	l.fill(blankCell(bg))
	return l
}

func (l *Line) fill(c Cell) {
	for i := range l.Cells {
		l.Cells[i] = c
	}
}

// width returns the column width of the cell at x: 2 for the first half of a
// wide character, 0 for its second half (and outside the line).
func (l *Line) width(x int) int {
	if x < 0 || x >= len(l.Cells) {
		return 0
	}
	return int(l.Cells[x].W)
}

func (l *Line) hasContent(x int) bool {
	return x >= 0 && x < len(l.Cells) && l.Cells[x].R != 0
}

func (l *Line) set(x int, c Cell) {
	if x >= 0 && x < len(l.Cells) {
		l.Cells[x] = c
	}
}

// replace overwrites the cells [start, end), clearing the orphaned half of a
// wide character cut by either edge.
func (l *Line) replace(start, end int, fill Cell) {
	if l.width(start-1) == 2 {
		l.set(start-1, fill)
	}
	if end < len(l.Cells) && l.width(end-1) == 2 {
		l.set(end, fill)
	}
	for x := start; x < end && x < len(l.Cells); x++ {
		l.set(x, fill)
	}
}

func (l *Line) insert(pos, n int, fill Cell) {
	if pos < 0 || pos >= len(l.Cells) {
		return
	}
	if l.width(pos-1) == 2 {
		l.set(pos-1, fill)
	}
	n = min(n, len(l.Cells)-pos)
	copy(l.Cells[pos+n:], l.Cells[pos:])
	for x := pos; x < pos+n; x++ {
		l.Cells[x] = fill
	}
	if last := len(l.Cells) - 1; l.width(last) == 2 {
		l.set(last, fill)
	}
}

func (l *Line) remove(pos, n int, fill Cell) {
	if pos < 0 || pos >= len(l.Cells) {
		return
	}
	n = min(n, len(l.Cells)-pos)
	copy(l.Cells[pos:], l.Cells[pos+n:])
	for x := len(l.Cells) - n; x < len(l.Cells); x++ {
		l.Cells[x] = fill
	}
	if l.width(pos-1) == 2 {
		l.set(pos-1, fill)
	}
	if l.width(pos) == 0 && !l.hasContent(pos) {
		l.set(pos, fill)
	}
}

func (l *Line) resize(cols int, fill Cell) {
	if cols <= len(l.Cells) {
		l.Cells = l.Cells[:cols]
		return
	}
	cells := make([]Cell, cols)
	n := copy(cells, l.Cells)
	for ; n < cols; n++ {
		cells[n] = fill
	}
	l.Cells = cells
}

// trimmedLength is the length up to the last cell with content.
func (l *Line) trimmedLength() int {
	for x := len(l.Cells) - 1; x >= 0; x-- {
		if l.Cells[x].R != 0 {
			return x + int(l.Cells[x].W)
		}
	}
	return 0
}

// copyFrom copies n cells, ignoring any part outside either line.
func (l *Line) copyFrom(src *Line, srcCol, dstCol, n int) {
	if srcCol < 0 || dstCol < 0 || srcCol >= len(src.Cells) || dstCol >= len(l.Cells) {
		return
	}
	n = min(n, len(src.Cells)-srcCol)
	if n > 0 {
		copy(l.Cells[dstCol:], src.Cells[srcCol:srcCol+n])
	}
}

type savedCursor struct {
	x, y int // y is absolute (history included)
	pen  pen
}

// buffer is the main or the alternate screen. lines holds the history followed
// by the visible rows, which start at base.
type buffer struct {
	lines    []*Line
	base     int
	x, y     int // x equals the column count while an autowrap is pending
	top, bot int // scroll region, inclusive
	saved    savedCursor
	history  int // maximum number of history lines
	reflows  bool
}

func newBuffer(rows, history int, reflows bool) *buffer {
	return &buffer{bot: rows - 1, history: history, reflows: reflows, saved: savedCursor{pen: defaultPen}}
}

func (b *buffer) fillViewport(cols, rows int, bg int32) {
	for len(b.lines) < rows {
		b.lines = append(b.lines, newLine(cols, bg))
	}
}

func (b *buffer) row(y int) *Line { return b.lines[b.base+y] }

// scroll moves the region up one line. Lines leaving a region that starts at
// the top of the screen enter the history.
func (b *buffer) scroll(cols, rows int, bg int32, wrapped bool) {
	topRow, bottomRow := b.base+b.top, b.base+b.bot
	if b.top != 0 {
		l := b.lines[topRow]
		copy(b.lines[topRow:bottomRow], b.lines[topRow+1:bottomRow+1])
		b.lines[bottomRow] = recycle(l, cols, bg, wrapped)
		return
	}
	full := len(b.lines) >= rows+b.history
	var l *Line
	if full {
		l = b.lines[0]
		b.lines[0] = nil
		b.lines = b.lines[1:]
		bottomRow--
	} else {
		b.base++
	}
	b.lines = append(b.lines, nil)
	copy(b.lines[bottomRow+2:], b.lines[bottomRow+1:])
	b.lines[bottomRow+1] = recycle(l, cols, bg, wrapped)
}

func recycle(l *Line, cols int, bg int32, wrapped bool) *Line {
	if l == nil || len(l.Cells) != cols {
		l = newLine(cols, bg)
	} else {
		l.fill(blankCell(bg))
	}
	l.Wrapped = wrapped
	return l
}

// rotate moves n rows of [from, to] out at one end and blanks in at the other.
func (b *buffer) rotateUp(from, to, n, cols int, bg int32) {
	rows := b.lines[b.base+from : b.base+to+1]
	n = min(n, len(rows))
	copy(rows, rows[n:])
	for i := len(rows) - n; i < len(rows); i++ {
		rows[i] = newLine(cols, bg)
	}
}

func (b *buffer) rotateDown(from, to, n, cols int, bg int32) {
	rows := b.lines[b.base+from : b.base+to+1]
	n = min(n, len(rows))
	copy(rows[n:], rows)
	for i := 0; i < n; i++ {
		rows[i] = newLine(cols, bg)
	}
}

func (b *buffer) clearHistory() {
	b.lines = append([]*Line(nil), b.lines[b.base:]...)
	b.base = 0
}

// resize mirrors xterm.js Buffer.resize with the windowsPty and
// reflowCursorLine options set: rows gained at the bottom are blank, because
// ConPTY cannot take lines back from the history, and the line holding the
// cursor is rewrapped like any other, as ConPTY does.
func (b *buffer) resize(oldCols, oldRows, cols, rows int) {
	null := blankCell(colorDefault)
	if len(b.lines) > 0 {
		if oldCols < cols {
			for _, l := range b.lines {
				l.resize(cols, null)
			}
		}
		for y := oldRows; y < rows; y++ {
			if len(b.lines) < rows+b.base {
				b.lines = append(b.lines, newLine(cols, colorDefault))
			}
		}
		for y := oldRows; y > rows; y-- {
			if len(b.lines) <= rows+b.base {
				continue
			}
			if len(b.lines) > b.base+b.y+1 {
				b.lines = b.lines[:len(b.lines)-1] // blank line below the cursor
			} else {
				b.base++
			}
		}
		b.trim(rows)
		b.x = min(b.x, cols-1)
		b.y = min(b.y, rows-1)
		b.saved.x = min(b.saved.x, cols-1)
		b.top = 0
	}
	b.bot = rows - 1

	if b.reflows && len(b.lines) > 0 {
		if cols > oldCols {
			b.reflowLarger(oldCols, cols, rows)
		} else if cols < oldCols {
			b.reflowSmaller(oldCols, cols, rows)
			for _, l := range b.lines {
				l.resize(cols, null)
			}
		}
	}
}

// cursorOffset returns the first row of the wrapped line holding the cursor and
// the cursor's distance in cells from the start of that line.
func (b *buffer) cursorOffset(cols int) (*Line, int) {
	y := b.base + b.y
	first, end := y, y+1
	for first > 0 && b.lines[first].Wrapped {
		first--
	}
	for end < len(b.lines) && b.lines[end].Wrapped {
		end++
	}
	offset := b.x
	for i := 0; i < y-first; i++ {
		offset += wrappedLength(b.lines[first:end], i, cols)
	}
	return b.lines[first], offset
}

// moveToOffset puts the cursor back on the character it was on before the line
// starting at first was rewrapped. xterm.js only keeps its column.
func (b *buffer) moveToOffset(first *Line, offset, cols, rows int) {
	for y, l := range b.lines {
		if l != first {
			continue
		}
		end := y + 1
		for end < len(b.lines) && b.lines[end].Wrapped {
			end++
		}
		i := 0
		for ; i < end-y-1; i++ {
			n := wrappedLength(b.lines[y:end], i, cols)
			if offset < n {
				break
			}
			offset -= n
		}
		b.x = min(offset, cols-1)
		b.y = min(max(y+i-b.base, 0), rows-1)
		return
	}
}

// trim drops the oldest lines beyond the history limit.
func (b *buffer) trim(rows int) {
	n := len(b.lines) - rows - b.history
	if n <= 0 {
		return
	}
	b.lines = append([]*Line(nil), b.lines[n:]...)
	b.base = max(b.base-n, 0)
	b.saved.y = max(b.saved.y-n, 0)
}

// wrappedLength is the length of row i of a wrapped group, not counting the
// cell left empty when a wide character moved to the next row.
func wrappedLength(group []*Line, i, cols int) int {
	if i == len(group)-1 {
		return group[i].trimmedLength()
	}
	endsInNull := !group[i].hasContent(cols-1) && group[i].width(cols-1) == 1
	if endsInNull && group[i+1].width(0) == 2 {
		return cols - 1
	}
	return cols
}

func (b *buffer) reflowLarger(oldCols, cols, rows int) {
	null := blankCell(colorDefault)
	kept := make([]*Line, 0, len(b.lines))
	removed := 0
	for y := 0; y < len(b.lines); {
		end := y + 1
		for end < len(b.lines) && b.lines[end].Wrapped {
			end++
		}
		group := b.lines[y:end]
		if len(group) == 1 {
			kept = append(kept, group...)
			y = end
			continue
		}

		dst, dstCol := 0, wrappedLength(group, 0, oldCols)
		src, srcCol := 1, 0
		for src < len(group) {
			srcLen := wrappedLength(group, src, oldCols)
			n := min(srcLen-srcCol, cols-dstCol)
			group[dst].copyFrom(group[src], srcCol, dstCol, n)
			if dstCol += n; dstCol == cols {
				dst++
				dstCol = 0
			}
			if srcCol += n; srcCol == srcLen {
				src++
				srcCol = 0
			}
			// A wide character must not be split across rows.
			if dstCol == 0 && dst != 0 && group[dst-1].width(cols-1) == 2 {
				group[dst].copyFrom(group[dst-1], cols-1, 0, 1)
				dstCol++
				group[dst-1].set(cols-1, null)
			}
		}
		if dst < len(group) {
			group[dst].replace(dstCol, cols, null)
		}

		drop := 0
		for i := len(group) - 1; i > 0; i-- {
			if i <= dst && group[i].trimmedLength() != 0 {
				break
			}
			drop++
		}
		kept = append(kept, group[:len(group)-drop]...)
		removed += drop
		y = end
	}
	if removed == 0 {
		return
	}
	b.lines = kept
	for i := 0; i < removed; i++ {
		if b.base > 0 {
			b.base--
			continue
		}
		if b.y > 0 {
			b.y--
		}
		if len(b.lines) < rows {
			b.lines = append(b.lines, newLine(cols, colorDefault))
		}
	}
	b.saved.y = max(b.saved.y-removed, 0)
}

// smallerLengths returns the row lengths of a wrapped group at the new width.
func smallerLengths(group []*Line, oldCols, cols int) []int {
	needed := 0
	for i := range group {
		needed += wrappedLength(group, i, oldCols)
	}
	var lengths []int
	srcCol, src := 0, 0
	for available := 0; available < needed; {
		if needed-available < cols {
			return append(lengths, needed-available)
		}
		srcCol += cols
		if n := wrappedLength(group, src, oldCols); srcCol > n {
			srcCol -= n
			src++
		}
		length := cols
		if src < len(group) && group[src].width(srcCol-1) == 2 {
			srcCol--
			length--
		}
		lengths = append(lengths, length)
		available += length
	}
	return lengths
}

func (b *buffer) reflowSmaller(oldCols, cols, rows int) {
	if cols < 2 {
		return // a wide character can never fit
	}
	null := blankCell(colorDefault)
	limit := rows + b.history
	type insertion struct {
		start int // counts the lines inserted by earlier (lower) insertions
		lines []*Line
	}
	var inserts []insertion
	inserted := 0
	// Lines dropped below the cursor on the way are still rewrapped, as in xterm.js.
	all := b.lines
	for y := len(all) - 1; y >= 0; y-- {
		if l := all[y]; !l.Wrapped && l.trimmedLength() <= cols {
			continue
		}
		end := y + 1
		for all[y].Wrapped && y > 0 {
			y--
		}
		group := append([]*Line(nil), all[y:end]...)

		lastLen := group[len(group)-1].trimmedLength()
		lengths := smallerLengths(group, oldCols, cols)
		if len(lengths) == 0 {
			continue
		}
		added := len(lengths) - len(group)
		var trimmed int
		if b.base == 0 && b.y != len(b.lines)-1 {
			trimmed = max(0, b.y-limit+added)
		} else {
			trimmed = max(0, len(b.lines)-limit+added)
		}
		old := len(group)
		for i := 0; i < added; i++ {
			l := newLine(cols, colorDefault)
			l.Wrapped = true
			group = append(group, l)
		}
		if added > 0 {
			inserts = append(inserts, insertion{y + old + inserted, group[old:]})
			inserted += added
		}

		// Move the cells backwards so rows can be rewritten in place.
		dst := len(lengths) - 1
		dstCol := lengths[dst]
		src, srcCol := old-1, lastLen
		for src >= 0 && dst >= 0 {
			n := min(srcCol, dstCol)
			group[dst].copyFrom(group[src], srcCol-n, dstCol-n, n)
			if dstCol -= n; dstCol == 0 {
				if dst--; dst >= 0 {
					dstCol = lengths[dst]
				}
			}
			if srcCol -= n; srcCol == 0 {
				src--
				srcCol = wrappedLength(group, max(src, 0), oldCols)
			}
		}
		for i, l := range group {
			if i < len(lengths) && lengths[i] < cols {
				l.set(lengths[i], null)
			}
		}

		for i := 0; i < added-trimmed; i++ {
			switch {
			case b.base == 0 && b.y < rows-1:
				b.y++
				b.lines = b.lines[:len(b.lines)-1]
			case b.base == 0:
				b.base++
			case b.base < min(limit, len(b.lines)+inserted)-rows:
				b.base++
			}
		}
		b.saved.y = min(b.saved.y+added, b.base+rows-1)
	}
	if inserted == 0 {
		return
	}
	// Fill from the bottom, so the oldest lines are dropped at the limit.
	size := min(limit, len(b.lines)+inserted)
	lines := make([]*Line, size)
	src, done := len(b.lines)-1, 0
	for i := size - 1; i >= 0; {
		if len(inserts) > 0 && inserts[0].start > src+done {
			added := inserts[0].lines
			inserts = inserts[1:]
			done += len(added)
			for n := len(added) - 1; n >= 0 && i >= 0; n-- {
				lines[i] = added[n]
				i--
			}
			continue
		}
		lines[i] = b.lines[src]
		src--
		i--
	}
	b.lines = lines
}
