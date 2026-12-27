import { state, getActiveTab, findTabByPane, layoutLeafIds } from './state.js';
import { showToast, showConfirm } from './ui.js';
import { icon, iconButton } from './icons.js';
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
let closeMenuFn = null;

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

async function confirmClose(sessionId, paneId) {
    if (await showConfirm('Close Terminal', 'Are you sure you want to close this terminal pane?')) {
        await closePane(sessionId, paneId);
    }
}

export function createPaneHeader(paneEl, sess, paneId, zoomed) {
    const header = document.createElement('div');
    header.className = 'pane-header';
    header.draggable = true;
    header.title = 'Drag to move · double-click to zoom · right-click for more';

    // Titles come from the terminal program: text only, never HTML.
    const title = document.createElement('span');
    title.className = 'pane-title';
    title.textContent = paneTitle(sess, paneId);
    header.appendChild(title);

    const buttons = document.createElement('span');
    buttons.className = 'pane-buttons';
    buttons.appendChild(headerButton('server', 'SSH Manager', () => openSSHManager(sess.id, paneId)));
    const zoom = headerButton(zoomed ? 'minimize-2' : 'maximize-2', `${zoomed ? 'Unzoom' : 'Zoom'} (Ctrl + Shift + Enter)`, () => toggleZoom(paneId));
    zoom.classList.toggle('on', zoomed);
    buttons.appendChild(zoom);
    buttons.appendChild(headerButton('eye-off', 'Hide Pane', () => hidePane(paneId)));
    buttons.appendChild(headerButton('ellipsis', 'Pane Menu', (btn) => {
        const r = btn.getBoundingClientRect();
        openPaneMenu(paneId, r.left, r.bottom + 4);
    }));
    const close = headerButton('x', 'Close Terminal', () => confirmClose(sess.id, paneId));
    close.classList.add('pane-btn-close');
    buttons.appendChild(close);
    header.appendChild(buttons);

    header.addEventListener('dblclick', (e) => {
        if (!e.target.closest('.pane-btn')) toggleZoom(paneId);
    });
    header.addEventListener('contextmenu', (e) => {
        e.preventDefault();
        openPaneMenu(paneId, e.clientX, e.clientY);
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

export function dismissPaneMenu() {
    if (closeMenuFn) closeMenuFn();
}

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

export function openPaneMenu(paneId, x, y) {
    dismissPaneMenu();
    const sess = state.activeSession;
    const tab = getActiveTab(sess);
    if (!tab || !sess.panes[paneId]) return;

    const menu = document.createElement('div');
    menu.className = 'move-pane-menu';
    const header = (text) => {
        const el = document.createElement('div');
        el.className = 'move-pane-menu-header';
        el.textContent = text;
        menu.appendChild(el);
    };
    const item = (iconName, text, onClick, tag) => {
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'move-pane-menu-item';
        if (iconName) btn.appendChild(icon(iconName, 14));
        if (tag) {
            const tagEl = document.createElement('span');
            tagEl.className = 'move-pane-menu-pos';
            tagEl.textContent = tag;
            btn.appendChild(tagEl);
        }
        const label = document.createElement('span');
        label.className = 'move-pane-menu-label';
        label.textContent = text;
        btn.appendChild(label);
        btn.addEventListener('click', () => {
            dismissPaneMenu();
            onClick();
        });
        menu.appendChild(btn);
    };
    const split = (direction) => {
        setActivePane(paneId);
        splitCurrentPane(direction);
    };

    item(zoomedPaneId(sess, tab) ? 'minimize-2' : 'maximize-2', zoomedPaneId(sess, tab) ? 'Unzoom' : 'Zoom', () => toggleZoom(paneId));
    item('columns-2', 'Split right', () => split('vertical'));
    item('rows-2', 'Split down', () => split('horizontal'));
    item('eye-off', 'Hide', () => hidePane(paneId));
    item('server', 'SSH Manager', () => openSSHManager(sess.id, paneId));
    item('x', 'Close', () => confirmClose(sess.id, paneId));

    const positions = positionLabels(tab);
    const others = layoutLeafIds(tab.layout)
        .filter(id => id !== paneId && sess.panes[id] && !isPaneHidden(sess.id, id));
    if (others.length > 0) {
        header('Swap with:');
        others.forEach(id => item('arrow-left-right', describePane(sess.panes[id]), () => swapPanes(paneId, id), positions.get(id)));
    }

    // Other tabs, and a new one unless the pane is already alone in its tab.
    const tabTargets = sess.tabs
        .map((t, i) => ({ id: t.id, icon: 'app-window', label: tabLabel(t, i) }))
        .filter(t => t.id !== findTabByPane(sess, paneId)?.id);
    if (layoutLeafIds(tab.layout).length > 1) tabTargets.push({ id: '', icon: 'plus', label: 'New tab' });
    if (tabTargets.length > 0) {
        header('Move to tab:');
        tabTargets.forEach(t => item(t.icon, t.label, () => movePaneToTab(paneId, t.id)));
    }

    header('Move focus with:');
    NAV_MODES.forEach(mode => item(navMode() === mode.id ? 'check' : 'circle', mode.label, () => {
        localStorage.setItem(NAV_KEY, mode.id);
        showToast(`Pane focus keys: ${mode.label}`, 'info');
    }));

    // Keep the menu inside the window.
    document.body.appendChild(menu);
    const rect = menu.getBoundingClientRect();
    menu.style.left = `${Math.max(4, Math.min(x, window.innerWidth - rect.width - 4))}px`;
    menu.style.top = `${Math.max(4, Math.min(y, window.innerHeight - rect.height - 4))}px`;

    const onMouseDown = (e) => {
        if (!menu.contains(e.target)) dismissPaneMenu();
    };
    const onKeyDown = (e) => {
        if (e.key === 'Escape') dismissPaneMenu();
    };
    setTimeout(() => {
        if (closeMenuFn) document.addEventListener('mousedown', onMouseDown, true);
    }, 0);
    document.addEventListener('keydown', onKeyDown);
    closeMenuFn = () => {
        document.removeEventListener('mousedown', onMouseDown, true);
        document.removeEventListener('keydown', onKeyDown);
        menu.remove();
        closeMenuFn = null;
    };
}

// --- Keyboard ---

function navMode() {
    return localStorage.getItem(NAV_KEY) || 'alt';
}

// neighborPaneId returns the nearest pane on screen in the arrow's direction.
function neighborPaneId(fromId, key) {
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

export function initPaneEvents() {
    // Capture phase: these keys are taken from the terminal only when they
    // actually do something; otherwise the program in it receives them.
    window.addEventListener('keydown', (e) => {
        if (!state.activeSession || !state.activePaneId || e.metaKey) return;
        if (document.querySelector('.modal:not(.hidden)')) return;
        if (e.target !== document.body && !e.target.closest?.('.pane-element')) return;

        let handled = false;
        if (e.key === 'Enter' && e.ctrlKey && e.shiftKey && !e.altKey) {
            handled = toggleZoom(state.activePaneId);
        } else if (e.key.startsWith('Arrow') && e.altKey && !e.shiftKey) {
            const mode = navMode();
            if (mode === 'off' || e.ctrlKey !== (mode === 'ctrl-alt')) return;
            const next = neighborPaneId(state.activePaneId, e.key);
            if (next) {
                setActivePane(next);
                handled = true;
            }
        }
        if (handled) {
            e.preventDefault();
            e.stopPropagation();
        }
    }, true);
}
