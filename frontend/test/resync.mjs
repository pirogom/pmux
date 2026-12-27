// Compares terminals restored from RenderResync() with terminals that saw the
// whole stream. Run by TestResyncMatchesXterm (pkg/termlib), which sends one
// JSON case per line and reads one JSON result per line.
import readline from 'node:readline';
import xterm from '@xterm/headless';
import unicode from '@xterm/addon-unicode11';

const HAS_EXTENDED = 0x10000000;
const FLAGS = 0xfc000000;

// color drops the bits a color mode does not use, which keep stale values.
function color(v) {
    const mode = v & 0x3000000;
    if (mode === 0) return 'default';
    return mode === 0x3000000 ? v & 0xffffff : `p${v & 0xff}`;
}
const attrs = (fg, bg) => `${color(fg)}|${color(bg)}|${(fg & FLAGS) >>> 26}|${(bg & ~HAS_EXTENDED & FLAGS) >>> 26}`;

function open(cols, rows) {
    // The same options as the panes in src/workspace.js.
    const term = new xterm.Terminal({
        cols, rows, scrollback: 1000, allowProposedApi: true, reflowCursorLine: true,
        windowsPty: { backend: 'conpty', buildNumber: 22621 }
    });
    term.loadAddon(new unicode.Unicode11Addon());
    term.unicode.activeVersion = '11';
    return term;
}

function step(term, { write, resize, cursor }) {
    if (resize) term.resize(...resize);
    if (cursor) term._core.writeSync(Buffer.from(cursor, 'base64'));
    if (write) term._core.writeSync(Buffer.from(write, 'base64'));
}

function lineState(term, line, cols) {
    const cells = [];
    const cell = line.loadCell(0, new (term0.constructor)());
    for (let x = 0; x < cols; x++) {
        line.loadCell(x, cell);
        cells.push(cell.getChars()
            ? `${cell.getChars()}|${cell.getWidth()}|${attrs(cell.fg, cell.bg)}|${cell.isUnderline() ? cell.getUnderlineStyle() || 1 : 0}|${cell.hasExtendedAttrs() && term._oscLinkService.getLinkData(cell.extended.urlId)?.uri || ''}`
            : `|${cell.getWidth()}|${color(cell.bg)}`);
    }
    return cells;
}
const probe = open(2, 2);
const term0 = probe._core.buffers.normal.getNullCell();

// loose reports states no output can recreate: a cursor past a blank last column
// or outside the region in origin mode, a saved row below the screen,
// half a wide character, and wrapped rows whose text was erased. They are checked once, not followed up.
function loose(term) {
    const t = term._core, buf = t.buffers.active;
    const cell = (line, x) => line.loadCell(x, new (term0.constructor)());
    for (const b of [t.buffers.normal, t.buffers.alt]) {
        for (let y = 0; y < b.lines.length; y++) {
            const l = b.lines.get(y);
            for (let x = 0; x < t.cols; x++) if (l.getWidth(x) === 0 && !l.hasContent(x) && (x === 0 || l.getWidth(x - 1) !== 2) || l.getWidth(x) === 2 && (x + 1 === t.cols || l.getWidth(x + 1) !== 0)) return 'split';
        }
    }
    if (buf.x >= t.cols && !cell(buf.lines.get(buf.ybase + buf.y), t.cols - 1).getChars()
        && cell(buf.lines.get(buf.ybase + buf.y), t.cols - 1).getWidth()) return 'cursor';
    if (t.coreService.decPrivateModes.origin && (buf.y < buf.scrollTop || buf.y > buf.scrollBottom)) return 'cursor';
    const pen = t._inputHandler._curAttrData;
    if (pen.extended.underlineStyle && !(pen.fg & 0x10000000)) return 'style';
    // Only a program that never saves the cursor could notice this one.
    const alt = t.buffers.alt;
    if (buf !== alt && (alt.savedX || alt.savedY || alt.savedCurAttrData.fg || alt.savedCurAttrData.bg)) return 'saved';
    for (const b of [t.buffers.normal, t.buffers.alt]) {
        if (b.savedY - b.ybase >= t.rows || b.savedY < b.ybase || b.savedX >= t.cols) return 'saved';
        // Columns hidden by shrinking come back when the screen grows again.
        if (b === alt) for (let y = 0; y < b.lines.length; y++) if (b.lines.get(y).length > t.cols) return 'hidden';
        if (b.lines.length && b.lines.get(0).isWrapped) return 'wrapped'; // nothing to continue
        for (let y = 1; y < b.lines.length; y++) {
            if (b.lines.get(y).isWrapped && !softWrapped(b, y, t.cols)) return 'wrapped';
        }
    }
    return '';
}

function softWrapped(buf, y, cols) {
    const next = buf.lines.get(y), prev = buf.lines.get(y - 1);
    if (!next.hasContent(0) || !next.getWidth(0)) return false;
    return prev.hasContent(cols - 1) || prev.getWidth(cols - 1) === 0 
        || (next.getWidth(0) === 2 && color(next.getBg(0)) === color(prev.getBg(cols - 1)) && (prev.hasContent(cols - 2) || prev.getWidth(cols - 2) === 0));
}

// diff returns a description of the first difference, or ''.
function diff(a, b) {
    const ca = a._core, cb = b._core;
    const skip = loose(a);
    if (skip === 'split') return '';
    const state = (t, name) => {
        const buf = t.buffers[name];
        return {
            // The alternate buffer keeps unreachable lines when it shrinks.
            length: name === 'alt' ? 0 : buf.lines.length, ybase: name === 'alt' ? 0 : buf.ybase,
            region: [buf.scrollTop, buf.scrollBottom],
            saved: [Math.min(buf.savedX, t.cols - 1), Math.min(Math.max(buf.savedY - buf.ybase, 0), t.rows - 1), attrs(buf.savedCurAttrData.fg, buf.savedCurAttrData.bg)]
        };
    };
    const globals = t => ({
        alt: t.buffers.active === t.buffers.alt,
        cursor: skip === 'cursor' ? null : [t.buffers.active.x, t.buffers.active.y],
        pen: attrs(t._inputHandler._curAttrData.fg, t._inputHandler._curAttrData.bg),
        modes: t.coreService.decPrivateModes, insert: t.coreService.modes.insertMode,
        hidden: t.coreService.isCursorHidden,
        mouse: [t.coreMouseService.activeProtocol, t.coreMouseService.activeEncoding]
    });
    const compare = (what, x, y) => {
        const [sx, sy] = [JSON.stringify(x), JSON.stringify(y)];
        return sx === sy ? '' : `${what}: live ${sx} restored ${sy}`;
    };
    let d = compare('state', globals(ca), globals(cb));
    for (const name of ['normal', 'alt']) {
        if (name === 'alt' && ca.buffers.active !== ca.buffers.alt) break;
        d ||= compare(name, state(ca, name), state(cb, name));
        const from = b => name === 'alt' ? b.ybase : 0;
        const la = { get: y => ca.buffers[name].lines.get(from(ca.buffers[name]) + y) };
        const lb = { get: y => cb.buffers[name].lines.get(from(cb.buffers[name]) + y) };
        const count = ca.buffers[name].lines.length - from(ca.buffers[name]);
        for (let y = 0; !d && y < count; y++) {
            const [ra, rb] = [lineState(ca, la.get(y), a.cols), lineState(cb, lb.get(y), a.cols)];
            for (let x = 0; !d && x < a.cols; x++) d = compare(`${name} line ${y} col ${x}`, ra[x], rb[x]);
            // The first line has nothing to continue.
            if (y > 0 && !(la.get(y).isWrapped && !softWrapped(ca.buffers[name], from(ca.buffers[name]) + y, a.cols))) d ||= compare(`${name} line ${y} wrapped`, la.get(y).isWrapped, lb.get(y).isWrapped);
        }
    }
    return d;
}

for await (const text of readline.createInterface({ input: process.stdin })) {
    const c = JSON.parse(text);
    if (c.widths) {
        // [first code point, width] of every run of equal widths.
        let bad = '';
        for (let i = 0; i < c.widths.length && !bad; i++) {
            const end = i + 1 < c.widths.length ? c.widths[i + 1][0] : 0x110000;
            for (let r = c.widths[i][0]; r < end; r++) {
                if (probe._core.unicodeService.wcwidth(r) === c.widths[i][1]) continue;
                bad = `width of U+${r.toString(16)}: model ${c.widths[i][1]}`;
                break;
            }
        }
        console.log(JSON.stringify({ diff: bad }));
        continue;
    }
    const live = open(...c.size);
    const restored = [];
    let result = '';
    try {
    for (let i = 0; i <= c.steps.length && !result; i++) {
        if (i > 0) {
            step(live, c.steps[i - 1]);
            // xterm.js bug: an alternate buffer that shrank while inactive
            // gets a history. The model does not follow.
            const { active, alt } = live._core.buffers;
            if (active === alt && alt.lines.maxLength !== live.rows) break;
            for (const r of restored) {
                step(r.term, c.steps[i - 1]);
                result ||= diff(live, r.term) && `after step ${i}, restored at ${r.at}: ${diff(live, r.term)}`;
            }
        }
        if (c.resync[i] === undefined || result) continue;
        const term = open(live.cols, live.rows);
        term._core.writeSync(Buffer.from(c.resync[i], 'base64'));
        const d = diff(live, term);
        if (d) result = `restored at ${i}: ${d}`;
        if (loose(live)) term.dispose();
        else restored.push({ at: i, term });
        // A few steps of continued output are enough to expose lost state.
        while (restored.length > (c.follow || 8)) restored.shift().term.dispose();
    }
    } catch (e) {
        // xterm.js throws on ED 1 at the end of the last row; nothing to compare.
        if (!e.stack.includes('eraseInDisplay')) throw e;
    }
    console.log(JSON.stringify({ diff: result }));
    live.dispose();
    restored.forEach(r => r.term.dispose());
}
