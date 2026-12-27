import { state, getActiveTab, findTabByPane, layoutLeafIds } from './state.js';
import { showToast, showConfirm } from './ui.js';
import { iconButton } from './icons.js';
import { withKeys, keysFor, menuItem, navOverrides, setShortcutOverrides } from './commands.js';
import { openMenu } from './menu.js';
import { openSSHManager } from './ssh.js';
import {
    setActivePane, hidePane, closePane, swapPanes, splitCurrentPane,
    rerenderActiveLayout, isPaneHidden, describePane
} from './workspace.js';
import { movePaneToTab, movePaneBeside, tabLabel } from './tabs.js';

// --- Pane Chrome ---
//
// Everything around a terminal: the header (title and buttons), the context
// menu, drag & drop, zoom and keyboard focus movement.

// A private drag type, so a terminal never accepts a dragged pane as text.
export const PANE_DRAG_TYPE = 'application/x-pmux-pane';

const NAV_KEY = 'pmux_pane_nav';
const NAV_MODES = [
    { id: 'alt', label: 'Alt + Arrows' },
    { id: 'ctrl-alt', label: 'Ctrl + Alt + Arrows' },
    { id: 'off', label: 'Off' }
];
const DROP_CLASSES = ['drop-left', 'drop-right', 'drop-top', 'drop-bottom', 'drop-center'];
const EDGE = 0.25; // share of a pane that counts as an edge drop zone

let dragSourceId = null;

// --- Zoom ---

const leavesKey = tab => layoutLeafIds(tab.layout).sort().join();

// zoomedPaneId returns the pane filling the given tab, if any. Zoom ends by
// itself once the tab gains or loses a pane.
export function zoomedPaneId(sess, tab) {
    const zoom = tab && state.zoomed[tab.id];
    if (!zoom) return null;
    if (zoom.leaves !== leavesKey(tab) || isPaneHidden(sess.id, zoom.paneId)) {
        delete state.zoomed[tab.id];
        return null;
    }
    return zoom.paneId;
}

// toggleZoom returns false when there is nothing to zoom or unzoom.
export function toggleZoom(paneId) {
    const sess = state.activeSession;
    const tab = getActiveTab(sess);
    if (!tab || !paneId) return false;
    if (zoomedPaneId(sess, tab)) {
        delete state.zoomed[tab.id];
    } else {
        const visible = layoutLeafIds(tab.layout).filter(id => !isPaneHidden(sess.id, id));
        if (visible.length < 2) return false;
        state.zoomed[tab.id] = { paneId, leaves: leavesKey(tab) };
    }
    setActivePane(paneId);
    rerenderActiveLayout();
    return true;
}

// --- Header ---

function paneTitle(sess, paneId) {
    const base = describePane(sess.panes[paneId]);
    let title = state.activePanesMap.get(paneId)?.title || '';
    // Shells often report their own executable path; its name is enough.
    if (/^[a-z]:\\.*\.exe$/i.test(title)) title = title.split('\\').pop();
    return title ? `${base} — ${title}` : base;
}

export function updatePaneTitle(paneId) {
    const el = document.querySelector(`#pane-box-${paneId} .pane-title`);
    const sess = state.activeSession;
    if (!el || !sess?.panes[paneId]) return;
    el.textContent = paneTitle(sess, paneId);
    el.title = sess.panes[paneId].workDir || el.textContent;
}

function headerButton(iconName, title, onClick) {
    const btn = iconButton(iconName, title, 'pane-btn');
    btn.addEventListener('click', (e) => {
        e.stopPropagation();
        onClick(btn);
    });
    return btn;
}

export async function confirmClose(sessionId, paneId) {
    if (await showConfirm('Close Pane', 'Close this pane? The program running in it will be ended.', { danger: true, confirmLabel: 'Close' })) {
        await closePane(sessionId, paneId);
    }
}

export function createPaneHeader(paneEl, sess, paneId, zoomed) {
    const header = document.createElement('div');
    header.className = 'pane-header';
    header.draggable = true;
    header.title = 'Drag to move · double-click to zoom · right-click for more';

    const lock = headerButton('lock', withKeys('All keys go to this pane. Click to turn off', 'pane.lock'), () => togglePaneLock(paneId));
    lock.classList.add('pane-lock');
    lock.classList.toggle('hidden', !isPaneLocked(paneId));
    header.appendChild(lock);

    // Titles come from the terminal program: text only, never HTML.
    const title = document.createElement('span');
    title.className = 'pane-title';
    title.textContent = paneTitle(sess, paneId);
    header.appendChild(title);

    const buttons = document.createElement('span');
    buttons.className = 'pane-buttons';
    buttons.appendChild(headerButton('server', 'SSH Manager', () => openSSHManager(sess.id, paneId)));
    const zoom = headerButton(zoomed ? 'minimize-2' : 'maximize-2', withKeys(zoomed ? 'Unzoom' : 'Zoom', 'pane.zoom'), () => toggleZoom(paneId));
    zoom.classList.toggle('on', zoomed);
    buttons.appendChild(zoom);
    buttons.appendChild(headerButton('eye-off', 'Hide Pane', () => hidePane(paneId)));
    buttons.appendChild(headerButton('ellipsis', 'Pane Menu', (btn) => openPaneMenu(paneId, { anchor: btn })));
    const close = headerButton('x', withKeys('Close Pane', 'pane.close'), () => confirmClose(sess.id, paneId));
    close.classList.add('pane-btn-close');
    buttons.appendChild(close);
    header.appendChild(buttons);

    header.addEventListener('dblclick', (e) => {
        if (!e.target.closest('.pane-btn')) toggleZoom(paneId);
    });
    header.addEventListener('contextmenu', (e) => {
        e.preventDefault();
        openPaneMenu(paneId, { x: e.clientX, y: e.clientY });
    });
    header.addEventListener('dragstart', (e) => {
        dragSourceId = paneId;
        paneEl.classList.add('drag-source');
        document.body.classList.add('pane-drag-active');
        e.dataTransfer.effectAllowed = 'move';
        e.dataTransfer.setData(PANE_DRAG_TYPE, paneId);
    });
    header.addEventListener('dragend', endPaneDrag);
    return header;
}

// --- Key Lock ---

// Panes whose program receives every key, pmux shortcuts included.
const lockedPanes = new Set();

export const isPaneLocked = paneId => lockedPanes.has(paneId);

export function togglePaneLock(paneId) {
    const locked = !lockedPanes.delete(paneId);
    if (locked) lockedPanes.add(paneId);
    document.querySelector(`#pane-box-${paneId} .pane-lock`)?.classList.toggle('hidden', !locked);
    const keys = keysFor('pane.lock');
    showToast(locked
        ? `All keys now go to this pane. ${keys ? `Press ${keys}` : 'Click its lock icon'} to turn this off.`
        : 'pmux shortcuts work in this pane again.', 'info');
}

// --- Terminal Context Menu ---

// openTerminalMenu shows the right-click menu. A program that uses the mouse
// gets the click itself; Shift opens the menu there, as it selects text there.
export function openTerminalMenu(paneId, e) {
    e.preventDefault();
    const { term } = state.activePanesMap.get(paneId);
    if (term.modes.mouseTrackingMode !== 'none' && !e.shiftKey) return;
    setActivePane(paneId);
    openMenu([
        menuItem('terminal.copy'), menuItem('terminal.paste'), menuItem('terminal.selectAll'),
        { separator: true },
        menuItem('terminal.search'), menuItem('terminal.clearScrollback'),
        { separator: true },
        menuItem('pane.splitRight'), menuItem('pane.splitDown')
    ], { x: e.clientX, y: e.clientY });
}

// clearScrollback drops the pane's history in the daemon and in every window.
export function clearScrollback(paneId) {
    const { ws } = state.activePanesMap.get(paneId);
    if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'clear-scrollback' }));
}

// --- Drag & Drop ---

export function endPaneDrag() {
    dragSourceId = null;
    document.body.classList.remove('pane-drag-active');
    document.querySelectorAll('.pane-element').forEach(el => el.classList.remove('drag-source', ...DROP_CLASSES));
}

// dropSide maps the pointer to an edge of the pane, or to its center.
function dropSide(el, e) {
    const r = el.getBoundingClientRect();
    const x = (e.clientX - r.left) / r.width;
    const y = (e.clientY - r.top) / r.height;
    const nearest = Math.min(x, 1 - x, y, 1 - y);
    if (nearest > EDGE) return 'center';
    if (nearest === x) return 'left';
    if (nearest === 1 - x) return 'right';
    return nearest === y ? 'top' : 'bottom';
}

// Dropping on an edge splits the target on that side; on the center it swaps.
export function addPaneDropTarget(paneEl, paneId) {
    const clear = () => paneEl.classList.remove(...DROP_CLASSES);
    paneEl.addEventListener('dragover', (e) => {
        if (!dragSourceId || dragSourceId === paneId) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = 'move';
        clear();
        paneEl.classList.add(`drop-${dropSide(paneEl, e)}`);
    });
    paneEl.addEventListener('dragleave', (e) => {
        if (!paneEl.contains(e.relatedTarget)) clear();
    });
    paneEl.addEventListener('drop', (e) => {
        const source = e.dataTransfer.getData(PANE_DRAG_TYPE);
        if (!source || source === paneId || !state.activeSession?.panes[source]) return;
        e.preventDefault();
        const side = dropSide(paneEl, e);
        endPaneDrag();
        if (side === 'center') swapPanes(source, paneId);
        else movePaneBeside(source, paneId, side);
    });
}

// --- Context Menu ---

function positionLabels(tab) {
    const labels = new Map();
    const walk = (node, prefix) => {
        if (node.id) {
            labels.set(node.id, prefix || 'center');
            return;
        }
        const sides = node.direction === 'horizontal' ? ['top', 'bottom'] : ['left', 'right'];
        node.children.forEach((child, i) => walk(child, prefix ? `${prefix}-${sides[i]}` : sides[i]));
    };
    walk(tab.layout, '');
    return labels;
}

export function openPaneMenu(paneId, position) {
    const sess = state.activeSession;
    const tab = getActiveTab(sess);
    if (!tab || !sess.panes[paneId]) return;

    const split = (direction) => {
        setActivePane(paneId);
        splitCurrentPane(direction);
    };
    const zoomed = zoomedPaneId(sess, tab);
    const items = [
        { icon: zoomed ? 'minimize-2' : 'maximize-2', label: zoomed ? 'Unzoom' : 'Zoom', hint: keysFor('pane.zoom'), run: () => toggleZoom(paneId) },
        { icon: 'columns-2', label: 'Split right', hint: keysFor('pane.splitRight'), run: () => split('vertical') },
        { icon: 'rows-2', label: 'Split down', hint: keysFor('pane.splitDown'), run: () => split('horizontal') },
        { icon: 'eye-off', label: 'Hide', run: () => hidePane(paneId) },
        { icon: 'server', label: 'SSH Manager', run: () => openSSHManager(sess.id, paneId) },
        {
            icon: isPaneLocked(paneId) ? 'check' : 'lock', label: 'Send all keys to this pane', hint: keysFor('pane.lock'),
            run: () => togglePaneLock(paneId)
        }
    ];

    const positions = positionLabels(tab);
    const others = layoutLeafIds(tab.layout)
        .filter(id => id !== paneId && sess.panes[id] && !isPaneHidden(sess.id, id));
    if (others.length > 0) {
        items.push({ header: 'Swap with' });
        others.forEach(id => items.push({
            icon: 'arrow-left-right', label: describePane(sess.panes[id]), hint: positions.get(id), run: () => swapPanes(paneId, id)
        }));
    }

    // Other tabs, and a new one unless the pane is already alone in its tab.
    const tabTargets = sess.tabs
        .map((t, i) => ({ id: t.id, icon: 'app-window', label: tabLabel(t, i) }))
        .filter(t => t.id !== findTabByPane(sess, paneId)?.id);
    if (layoutLeafIds(tab.layout).length > 1) tabTargets.push({ id: '', icon: 'plus', label: 'New tab' });
    if (tabTargets.length > 0) {
        items.push({ header: 'Move to tab' });
        tabTargets.forEach(t => items.push({ icon: t.icon, label: t.label, run: () => movePaneToTab(paneId, t.id) }));
    }

    items.push({ header: 'Move focus with' });
    NAV_MODES.forEach(mode => items.push({
        icon: navMode() === mode.id ? 'check' : 'circle',
        label: mode.label,
        run: () => {
            localStorage.setItem(NAV_KEY, mode.id);
            setShortcutOverrides(navOverrides());
            showToast(`Pane focus keys: ${mode.label}`, 'info');
        }
    }));

    items.push({ separator: true }, { icon: 'x', label: 'Close', hint: keysFor('pane.close'), danger: true, run: () => confirmClose(sess.id, paneId) });
    openMenu(items, position);
}

// --- Keyboard ---

function navMode() {
    return localStorage.getItem(NAV_KEY) || 'alt';
}

// neighborPaneId returns the nearest pane on screen in the arrow's direction.
export function neighborPaneId(fromId, key) {
    const from = document.getElementById(`pane-box-${fromId}`)?.getBoundingClientRect();
    if (!from) return null;
    const horizontal = key === 'ArrowLeft' || key === 'ArrowRight';
    let best = null;
    document.querySelectorAll('.pane-element').forEach(el => {
        const r = el.getBoundingClientRect();
        const gap = {
            ArrowLeft: from.left - r.right,
            ArrowRight: r.left - from.right,
            ArrowUp: from.top - r.bottom,
            ArrowDown: r.top - from.bottom
        }[key];
        const overlap = horizontal
            ? Math.min(from.bottom, r.bottom) - Math.max(from.top, r.top)
            : Math.min(from.right, r.right) - Math.max(from.left, r.left);
        if (gap < -1 || overlap <= 0) return;
        if (!best || gap < best.gap - 1 || (Math.abs(gap - best.gap) <= 1 && overlap > best.overlap)) {
            best = { id: el.id.slice('pane-box-'.length), gap, overlap };
        }
    });
    return best?.id || null;
}

export function focusNeighbor(key) {
    const next = neighborPaneId(state.activePaneId, key);
    if (next) setActivePane(next);
}
