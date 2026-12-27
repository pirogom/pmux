import { SearchAddon } from '@xterm/addon-search';
import { state } from './state.js';
import { hydrateIcons } from './icons.js';
import { isLightTheme } from './settings.js';

// --- Terminal Search ---
//
// One search bar, shown over the top right corner of the pane it searches. It
// lives outside the pane element, which is rebuilt on layout changes.

const barEl = document.getElementById('search-bar');
const inputEl = document.getElementById('search-input');
const countEl = document.getElementById('search-count');

const decorations = () => ({
    matchBackground: isLightTheme() ? '#f7e3a1' : '#5a4a1e',
    matchOverviewRuler: '#d19a66',
    activeMatchBackground: isLightTheme() ? '#f2ad3d' : '#a8701a',
    activeMatchColorOverviewRuler: '#ffffff'
});

let paneId = null;
let options = { caseSensitive: false, regex: false };

function addonOf(id) {
    const entry = state.activePanesMap.get(id);
    if (!entry) return null;
    if (!entry.search) {
        entry.search = new SearchAddon();
        entry.term.loadAddon(entry.search);
        entry.search.onDidChangeResults(({ resultIndex, resultCount }) => {
            if (id === paneId) showCount(resultIndex, resultCount);
        });
    }
    return entry.search;
}

function showCount(index, count) {
    const none = count === 0 && inputEl.value !== '';
    barEl.classList.toggle('no-match', none);
    if (none) countEl.textContent = 'No results';
    else if (count === 0) countEl.textContent = '';
    // Beyond the highlight limit the add-on does not know the position.
    else countEl.textContent = index < 0 ? `${count}+` : `${index + 1} of ${count}`;
}

// The current match is the selection, which hides its decoration. Give the
// selection of the unfocused terminal that colour while the bar is open.
function markCurrentMatch(term, on) {
    term.options.theme = { ...term.options.theme, selectionInactiveBackground: on ? decorations().activeMatchBackground : undefined };
}

// find moves to the next match below, or above. Both wrap around.
function find(down, incremental = false) {
    const search = addonOf(paneId);
    if (!search) return closeSearch();
    const term = inputEl.value;
    if (options.regex) {
        try {
            new RegExp(term);
        } catch (e) {
            search.clearDecorations();
            barEl.classList.add('no-match');
            countEl.textContent = 'Invalid regex';
            return;
        }
    }
    if (!term) {
        search.clearDecorations();
        state.activePanesMap.get(paneId).term.clearSelection();
        showCount(-1, 0);
        return;
    }
    const opts = { ...options, incremental, decorations: decorations() };
    if (down) search.findNext(term, opts);
    else search.findPrevious(term, opts);
}

// restart searches again from the bottom, where the newest output is. The add-on
// keeps its old highlights when only the options changed, so they are removed.
function restart() {
    state.activePanesMap.get(paneId)?.term.clearSelection();
    addonOf(paneId)?.clearDecorations();
    find(false);
}

export function openSearch(id) {
    const entry = state.activePanesMap.get(id);
    if (!entry) return;
    if (paneId && paneId !== id) closeSearch(false);
    const selection = entry.term.getSelection();
    paneId = id;
    barEl.classList.remove('hidden');
    markCurrentMatch(entry.term, true);
    placeSearchBar();
    if (selection && !selection.includes('\n')) inputEl.value = selection;
    inputEl.focus();
    inputEl.select();
    if (inputEl.value) find(false);
}

export function closeSearch(focusTerminal = true) {
    if (!paneId) return;
    const entry = state.activePanesMap.get(paneId);
    paneId = null;
    barEl.classList.add('hidden');
    entry?.search?.clearDecorations();
    if (entry) markCurrentMatch(entry.term, false);
    if (focusTerminal) entry?.term.focus();
}

// placeSearchBar follows the searched pane; without it on screen the bar closes.
export function placeSearchBar() {
    if (!paneId) return;
    const element = state.activePanesMap.get(paneId)?.element;
    if (!element?.isConnected || element.offsetWidth === 0) {
        closeSearch(barEl.contains(document.activeElement));
        return;
    }
    const r = element.getBoundingClientRect();
    barEl.style.top = `${r.top + 4}px`;
    barEl.style.right = `${window.innerWidth - r.right + 16}px`;
    barEl.style.maxWidth = `${r.width - 24}px`;
}

function toggle(name) {
    options = { ...options, [name]: !options[name] };
    barEl.querySelector(`[data-option="${name}"]`).setAttribute('aria-pressed', String(options[name]));
    restart();
    inputEl.focus();
}

export function initSearch() {
    hydrateIcons(barEl);
    inputEl.addEventListener('input', restart);
    barEl.addEventListener('keydown', (e) => {
        if (e.isComposing) return;
        if (e.key === 'Escape') closeSearch();
        else if (e.key === 'Enter' && e.target === inputEl) find(e.shiftKey);
        else if (e.altKey && e.code === 'KeyC') toggle('caseSensitive');
        else if (e.altKey && e.code === 'KeyR') toggle('regex');
        else return;
        e.preventDefault();
        e.stopPropagation();
    });
    barEl.querySelectorAll('[data-option]').forEach(btn => btn.addEventListener('click', () => toggle(btn.dataset.option)));
    document.getElementById('search-previous').addEventListener('click', () => find(false));
    document.getElementById('search-next').addEventListener('click', () => find(true));
    document.getElementById('search-close').addEventListener('click', () => closeSearch());
}
