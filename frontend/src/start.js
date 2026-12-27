import { state } from './state.js';
import { dom } from './dom.js';
import { icon } from './icons.js';
import { createSessionFromProfile } from './workspace.js';
import { openProfileModal } from './profiles.js';
import { commandById, keysFor } from './commands.js';

// --- Start Screen (shown while there is no session) ---

const RECENT_KEY = 'pmux_recent_profiles';
const MAX_PROFILES = 6;
const SHOWN_COMMANDS = ['palette.show', 'tab.new', 'pane.splitRight', 'pane.splitDown', 'pane.lock'];

function recentIds() {
    try {
        const ids = JSON.parse(localStorage.getItem(RECENT_KEY) || '[]');
        return Array.isArray(ids) ? ids : [];
    } catch (e) {
        return [];
    }
}

export function noteRecentProfile(id) {
    if (!id) return;
    const ids = [id, ...recentIds().filter(other => other !== id)].slice(0, MAX_PROFILES);
    localStorage.setItem(RECENT_KEY, JSON.stringify(ids));
}

// profilesByRecency lists every profile, the last used ones first.
export function profilesByRecency() {
    const ids = recentIds();
    const rank = p => (ids.includes(p.id) ? ids.indexOf(p.id) : ids.length);
    return [...(state.profiles || [])].sort((a, b) => rank(a) - rank(b));
}

function startButton(iconName, title, detail, onClick) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'start-item';
    const text = document.createElement('span');
    text.className = 'start-item-text';
    const name = document.createElement('span');
    name.className = 'start-item-name';
    name.textContent = title;
    const info = document.createElement('span');
    info.className = 'start-item-detail';
    info.textContent = detail;
    text.append(name, info);
    btn.append(icon(iconName, 16), text);
    btn.addEventListener('click', onClick);
    return btn;
}

export function renderStartScreen() {
    const list = document.getElementById('start-profiles');
    if (!list) return;
    list.replaceChildren(
        ...profilesByRecency().slice(0, MAX_PROFILES).map(prof =>
            startButton('square-terminal', prof.name, prof.workDir || prof.command, () => createSessionFromProfile(prof))),
        startButton('plus', 'New profile', 'Choose a shell and a working directory', () => openProfileModal())
    );
    document.getElementById('start-shortcuts').replaceChildren(...SHOWN_COMMANDS.filter(keysFor).map(id => {
        const row = document.createElement('div');
        const title = document.createElement('span');
        title.textContent = commandById(id).title;
        const keys = document.createElement('kbd');
        keys.textContent = keysFor(id);
        row.append(title, keys);
        return row;
    }));
}

export function showStartScreen() {
    dom.emptyStateEl.classList.remove('hidden');
    dom.terminalWorkspaceEl.replaceChildren(dom.emptyStateEl);
    renderStartScreen(); // finds its lists only while they are in the document
}
