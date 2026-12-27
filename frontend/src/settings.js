import { state } from './state.js';
import { apiGet, apiPost } from './api.js';
import { iconButton } from './icons.js';
import { openModal, closeModal, showToast, showConfirm } from './ui.js';
import { commands, commandById, commandForKeys, keysFor, setShortcutOverrides } from './commands.js';
import { keyName } from './keybindings.js';
import { reflowAllPanes } from './viewport.js';
import { themes, DEFAULT_THEME } from './themes.js';

// --- Settings ---
//
// Stored in the daemon's config and shared by every window. Only values that
// differ from the defaults are kept. The daemon enforces the same limits.

const DEFAULTS = {
    fontFamily: '', fontSize: 14, lineHeight: 1, theme: DEFAULT_THEME,
    cursorStyle: 'block', cursorBlink: true, scrollback: 1000, confirmPaste: true, shortcuts: {}
};
const LIMITS = { fontSize: [8, 32], lineHeight: [1, 2], scrollback: [100, 10000] };
const FONT_FALLBACK = '"Cascadia Code", "Fira Code", Consolas, monospace';

const modalEl = document.getElementById('settings-modal');

let saved = {};
let loaded = false; // whether saved holds what the daemon has stored
let saveTimer = null;
let saving = 0;

const settings = () => ({ ...DEFAULTS, ...saved });
export const confirmsPaste = () => settings().confirmPaste;

function fontStack(name) {
    const clean = name.trim();
    if (!clean) return FONT_FALLBACK;
    return `${/[",]/.test(clean) ? clean : `"${clean}"`}, ${FONT_FALLBACK}`;
}

const colorsOf = s => (themes[s.theme] || themes[DEFAULT_THEME]).colors;

// terminalOptions returns the xterm.js options that follow the settings.
export function terminalOptions() {
    const s = settings();
    return {
        fontFamily: fontStack(s.fontFamily), fontSize: s.fontSize, lineHeight: s.lineHeight, theme: colorsOf(s),
        cursorStyle: s.cursorStyle, cursorBlink: s.cursorBlink, scrollback: s.scrollback
    };
}

export const isLightTheme = () => parseInt(colorsOf(settings()).background.slice(1, 3), 16) > 128;

// styleTerminalBox colors the area around the rows like the terminal.
export function styleTerminalBox(el) {
    el.style.setProperty('--bg-terminal', colorsOf(settings()).background);
}

function apply(next) {
    const before = JSON.stringify(terminalOptions());
    saved = next;
    setShortcutOverrides(saved.shortcuts);
    if (JSON.stringify(terminalOptions()) !== before) {
        state.activePanesMap.forEach(({ term, element }) => {
            term.options = terminalOptions();
            styleTerminalBox(element);
        });
        reflowAllPanes(true);
    }
    if (!modalEl.classList.contains('hidden')) renderSettings();
}

// applySavedSettings takes the settings from the daemon's config, unless a
// newer change made here is still on its way there.
export function applySavedSettings(ui) {
    if (saveTimer || saving) return;
    loaded = true;
    apply(ui || {});
    migrateFocusKeys();
}

// loadMissing gets the settings after they could not be read at startup. Saving
// replaces all of them, so a change made before that would erase the others.
async function loadMissing() {
    try {
        applySavedSettings((await apiGet('/api/config')).ui);
        showToast('Settings were not loaded yet. Please repeat the change.', 'warning');
    } catch (e) {
        showToast('Settings cannot be changed, loading them failed: ' + (e.message || e), 'error');
    }
}

function save(changes) {
    if (!loaded) {
        loadMissing();
        return;
    }
    const next = { ...saved, ...changes };
    Object.keys(DEFAULTS).forEach(key => {
        if (JSON.stringify(next[key]) === JSON.stringify(DEFAULTS[key])) delete next[key];
    });
    apply(next);
    clearTimeout(saveTimer);
    saveTimer = setTimeout(async () => {
        saveTimer = null;
        saving++;
        try {
            await apiPost('/api/config/ui', saved);
            localStorage.removeItem(OLD_FOCUS_KEYS);
        } catch (e) {
            showToast('Failed to save settings: ' + (e.message || e), 'error');
        } finally {
            saving--;
        }
    }, 300);
}

// Older versions kept the choice of focus keys in the window.
const OLD_FOCUS_KEYS = 'pmux_pane_nav';

function migrateFocusKeys() {
    const mode = localStorage.getItem(OLD_FOCUS_KEYS);
    if (!mode) return;
    if (mode !== 'ctrl-alt' && mode !== 'off') {
        localStorage.removeItem(OLD_FOCUS_KEYS);
        return;
    }
    const old = Object.fromEntries(['Left', 'Right', 'Up', 'Down']
        .map(d => [`pane.focus${d}`, mode === 'off' ? '' : `Ctrl+Alt+${d}`]));
    save({ shortcuts: { ...old, ...saved.shortcuts } });
}

// --- Font Size ---

const clamp = (value, [min, max]) => Math.min(max, Math.max(min, value));

export function changeFontSize(step) {
    save({ fontSize: step === 0 ? DEFAULTS.fontSize : clamp(settings().fontSize + step, LIMITS.fontSize) });
}

// --- Shortcuts ---

function setShortcuts(changes) {
    const shortcuts = { ...saved.shortcuts, ...changes };
    Object.keys(shortcuts).forEach(id => {
        if (shortcuts[id] === (commandById(id)?.keys || '')) delete shortcuts[id];
    });
    save({ shortcuts });
}

// A key that types a character cannot be a shortcut.
const isUsable = keys => /^(Ctrl|Alt)\+/.test(keys) || /(^|\+)F\d+$/.test(keys);
// Keys the programs in a terminal normally receive.
const isProgramKey = keys => /^(Ctrl|Alt)\+([A-Z0-9]|Left|Right|Up|Down)$/.test(keys);

async function assign(id, keys) {
    if (!isUsable(keys)) {
        showToast(`${keys} cannot be a shortcut. Combine the key with Ctrl or Alt.`, 'warning');
        return;
    }
    if (keys === keysFor(id)) return;
    const other = commandForKeys(keys);
    const notes = [];
    if (other) notes.push(`${keys} is the shortcut of "${other.title}", which will lose it.`);
    if (isProgramKey(keys)) notes.push(`Programs in the terminal will no longer receive ${keys}.`);
    if (notes.length > 0 && !await showConfirm(`Use ${keys}?`, notes.join('\n\n'), { confirmLabel: 'Use it' })) return;
    setShortcuts({ ...(other && { [other.id]: '' }), [id]: keys });
}

// record waits for the next key press on the button.
function record(btn, id) {
    btn.classList.add('recording');
    btn.textContent = 'Press keys, Esc to cancel';
    const stop = () => {
        btn.removeEventListener('keydown', onKey);
        btn.removeEventListener('blur', onBlur);
        btn.classList.remove('recording');
        btn.textContent = keysFor(id) || 'None';
    };
    const onBlur = () => stop();
    const onKey = (e) => {
        e.preventDefault();
        e.stopPropagation();
        const keys = keyName(e);
        if (!keys) return; // still only modifiers
        stop();
        if (keys !== 'Esc') assign(id, keys);
    };
    btn.addEventListener('keydown', onKey);
    btn.addEventListener('blur', onBlur);
}

function shortcutRow(cmd) {
    const row = document.createElement('div');
    row.className = 'shortcut-row';
    const title = document.createElement('span');
    title.textContent = cmd.title;
    const keys = document.createElement('button');
    keys.type = 'button';
    keys.className = 'shortcut-keys';
    keys.dataset.id = cmd.id;
    keys.textContent = keysFor(cmd.id) || 'None';
    keys.setAttribute('aria-label', `Shortcut of ${cmd.title}: ${keys.textContent}. Press to change`);
    keys.addEventListener('click', () => { if (!keys.classList.contains('recording')) record(keys, cmd.id); });
    const reset = iconButton('rotate-ccw', `Reset to ${cmd.keys || 'none'}`, 'icon-btn', 13);
    reset.disabled = keysFor(cmd.id) === (cmd.keys || '');
    reset.addEventListener('click', () => {
        const other = cmd.keys && commandForKeys(cmd.keys);
        setShortcuts({ ...(other && { [other.id]: '' }), [cmd.id]: cmd.keys || '' });
    });
    const remove = iconButton('x', 'Remove shortcut', 'icon-btn', 13);
    remove.disabled = !keysFor(cmd.id);
    remove.addEventListener('click', () => setShortcuts({ [cmd.id]: '' }));
    row.append(title, keys, reset, remove);
    return row;
}

// --- Dialog ---

const inputs = () => modalEl.querySelectorAll('[data-setting]');

function renderSettings() {
    const s = settings();
    inputs().forEach(el => {
        if (el.type === 'checkbox') el.checked = s[el.dataset.setting];
        else if (el !== document.activeElement || el.tagName === 'SELECT') el.value = s[el.dataset.setting];
    });
    // Rebuilding the rows must not lose the keyboard's place among them.
    const listEl = document.getElementById('shortcut-list');
    if (listEl.querySelector('.recording')) return;
    const buttons = () => [...listEl.querySelectorAll('button')];
    const focused = buttons().indexOf(document.activeElement);
    listEl.replaceChildren(...commands.map(shortcutRow));
    if (focused !== -1) {
        const btn = buttons()[focused];
        (btn.disabled ? btn.closest('.shortcut-row').querySelector('.shortcut-keys') : btn).focus();
    }
}

function readInput(el) {
    const key = el.dataset.setting;
    if (el.type === 'checkbox') return el.checked;
    if (!LIMITS[key]) return el.value.trim();
    const value = parseFloat(el.value);
    if (Number.isNaN(value)) return DEFAULTS[key];
    return clamp(key === 'lineHeight' ? value : Math.round(value), LIMITS[key]);
}

export function openSettings() {
    openModal(modalEl, closeSettings, { focus: modalEl.querySelector('[data-setting]'), backdrop: true });
    renderSettings();
}

function closeSettings() {
    closeModal(modalEl);
}

export function initSettings() {
    const themeEl = modalEl.querySelector('[data-setting="theme"]');
    themeEl.replaceChildren(...Object.entries(themes).map(([id, t]) => new Option(t.name, id)));
    inputs().forEach(el => el.addEventListener('change', () => {
        const value = readInput(el);
        if (el.type !== 'checkbox') el.value = value;
        save({ [el.dataset.setting]: value });
    }));
    document.getElementById('btn-close-settings').addEventListener('click', closeSettings);
    document.getElementById('btn-reset-settings').addEventListener('click', async () => {
        const ok = await showConfirm('Reset Settings', 'Return all settings and shortcuts to their defaults?', { confirmLabel: 'Reset', danger: true });
        if (ok) save({ ...DEFAULTS });
    });

    // Ctrl+wheel zooms the text. Touchpads
    // send many small steps, so they are added up.
    let wheel = 0;
    document.getElementById('terminal-container').addEventListener('wheel', (e) => {
        if (!e.ctrlKey || !e.target.closest('.xterm-instance')) return;
        e.preventDefault();
        e.stopPropagation();
        wheel += e.deltaY;
        if (Math.abs(wheel) < 50) return;
        changeFontSize(wheel < 0 ? 1 : -1);
        wheel = 0;
    }, { capture: true, passive: false });
}
