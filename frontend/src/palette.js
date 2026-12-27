import { state, getActiveTab } from './state.js';
import { icon } from './icons.js';
import { openModal, closeModal } from './ui.js';
import { commands, isEnabled, keysFor } from './commands.js';
import { attachToSession, createSessionFromProfile } from './workspace.js';
import { selectTab, tabLabel } from './tabs.js';
import { profilesByRecency } from './start.js';

// --- Command Palette ---

const modalEl = document.getElementById('palette');
const inputEl = document.getElementById('palette-input');
const listEl = document.getElementById('palette-list');

let entries = [];
let matches = [];
let selected = 0;

function collectEntries() {
    const sess = state.activeSession;
    const current = getActiveTab(sess);
    return [
        ...commands.filter(c => !c.hidden && isEnabled(c))
            .map(c => ({ icon: c.icon, title: c.title, detail: keysFor(c.id), isKeys: true, run: c.run })),
        ...(sess?.tabs || []).filter(t => t !== current)
            .map(t => ({ icon: 'app-window', title: tabLabel(t, sess.tabs.indexOf(t)), detail: 'Tab', run: () => selectTab(t.id) })),
        ...state.sessions.filter(s => s.id !== sess?.id)
            .map(s => ({ icon: 'terminal', title: s.name, detail: 'Session', run: () => attachToSession(s.id) })),
        ...profilesByRecency()
            .map(p => ({ icon: 'square-terminal', title: `New session: ${p.name}`, detail: 'Profile', run: () => createSessionFromProfile(p) }))
    ];
}

// score ranks an entry for the typed words: null without a match, lower first.
function score(entry, words) {
    const title = entry.title.toLowerCase();
    const text = entry.isKeys ? title : `${title} ${entry.detail.toLowerCase()}`;
    let total = 0;
    for (const word of words) {
        const at = text.indexOf(word);
        if (at === -1) return null;
        total += at === 0 ? 0 : /[\s\W]/.test(text[at - 1]) ? 1 : 2;
    }
    return total;
}

function render() {
    const words = inputEl.value.toLowerCase().split(/\s+/).filter(Boolean);
    matches = entries.map(entry => ({ entry, rank: score(entry, words) }))
        .filter(m => m.rank !== null)
        .sort((a, b) => a.rank - b.rank)
        .map(m => m.entry);
    listEl.replaceChildren(...matches.map((entry, i) => {
        const row = document.createElement('div');
        row.className = 'palette-item';
        row.id = `palette-item-${i}`;
        row.setAttribute('role', 'option');
        // Titles hold session, tab and profile names: text only, never HTML.
        const title = document.createElement('span');
        title.className = 'palette-title';
        title.textContent = entry.title;
        const detail = document.createElement(entry.isKeys && entry.detail ? 'kbd' : 'span');
        detail.className = 'palette-detail';
        detail.textContent = entry.detail;
        row.append(icon(entry.icon), title, detail);
        row.addEventListener('mousemove', () => select(i, false));
        row.addEventListener('click', () => run(entry));
        return row;
    }));
    if (matches.length === 0) {
        const empty = document.createElement('div');
        empty.className = 'palette-empty';
        empty.textContent = 'No matching commands';
        listEl.appendChild(empty);
    }
    select(0);
}

function select(index, scroll = true) {
    listEl.children[selected]?.removeAttribute('aria-selected');
    selected = index;
    const row = matches.length > 0 ? listEl.children[index] : null;
    row?.setAttribute('aria-selected', 'true');
    inputEl.setAttribute('aria-activedescendant', row ? row.id : '');
    if (scroll) row?.scrollIntoView({ block: 'nearest' });
}

function run(entry) {
    closePalette();
    entry.run();
}

function closePalette() {
    closeModal(modalEl);
}

export function openPalette() {
    entries = collectEntries();
    inputEl.value = '';
    openModal(modalEl, closePalette, { focus: inputEl, backdrop: true });
    render();
}

export function initPalette() {
    inputEl.addEventListener('input', render);
    inputEl.addEventListener('keydown', (e) => {
        if (e.isComposing || matches.length === 0) return;
        const target = {
            ArrowDown: (selected + 1) % matches.length,
            ArrowUp: (selected + matches.length - 1) % matches.length,
            PageDown: Math.min(selected + 10, matches.length - 1),
            PageUp: Math.max(selected - 10, 0)
        }[e.key];
        if (target !== undefined) select(target);
        else if (e.key === 'Enter') run(matches[selected]);
        else return;
        e.preventDefault();
    });
}
