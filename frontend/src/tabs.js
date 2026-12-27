import { state, getActiveTab, setActiveTab, layoutLeafIds } from './state.js';
import { apiPost } from './api.js';
import { showToast, showConfirm, focusActiveTerminal } from './ui.js';
import { icon, iconButton, setLabel } from './icons.js';
import { refreshSessions, attachToSession } from './workspace.js';
import { PANE_DRAG_TYPE, endPaneDrag, zoomedPaneId } from './pane.js';

// --- Session Tab Bar ---
//
// Each tab of a session has its own split layout. Tabs live in the daemon (and
// are shared by every client); which one is shown is chosen per window.

const TAB_DRAG_TYPE = 'application/x-pmux-tab';

let editingTabName = false;
let draggedTabId = null;

// paneId -> 'output' | 'bell' for panes that did something off screen.
const activity = new Map();

export function noteActivity(sessionId, paneId, bell) {
    const sess = state.activeSession;
    // The shown tab needs no mark; other sessions keep theirs until visited.
    if (sess?.id === sessionId && layoutLeafIds(getActiveTab(sess)?.layout).includes(paneId)) return;
    const next = bell || activity.get(paneId) === 'bell' ? 'bell' : 'output';
    if (activity.get(paneId) === next) return;
    activity.set(paneId, next);
    renderTabBar();
}

export function tabLabel(tab, index) {
    return tab.name || `Tab ${index + 1}`;
}

export function renderTabBar() {
    const bar = document.getElementById('tab-bar');
    // Rebuilding the bar would destroy the name input or the drag source.
    if (!bar || editingTabName || draggedTabId) return;

    const sess = state.activeSession;
    bar.classList.toggle('hidden', !sess);
    bar.innerHTML = '';
    if (!sess) return;

    const current = getActiveTab(sess);
    sess.tabs.forEach((tab, index) => {
        const tabEl = document.createElement('div');
        tabEl.className = 'tab';
        tabEl.classList.toggle('active', tab === current);
        tabEl.dataset.tabId = tab.id;
        tabEl.draggable = true;
        tabEl.title = tabLabel(tab, index);

        // Tab names are user-controlled: never parse them as HTML.
        const label = document.createElement('span');
        label.className = 'tab-label';
        label.textContent = tabLabel(tab, index);
        tabEl.appendChild(label);

        const paneIds = layoutLeafIds(tab.layout);
        if (tab === current) {
            paneIds.forEach(id => activity.delete(id));
            if (zoomedPaneId(sess, tab)) {
                tabEl.appendChild(marker('tab-zoom', 'maximize-2', 'A pane is zoomed'));
            }
        } else if (paneIds.some(id => activity.get(id) === 'bell')) {
            tabEl.appendChild(marker('tab-dot bell', 'bell', 'Bell'));
        } else if (paneIds.some(id => activity.has(id))) {
            tabEl.appendChild(marker('tab-dot', 'circle', 'New output'));
        }

        if (sess.tabs.length > 1) {
            tabEl.appendChild(iconButton('x', 'Close Tab', 'tab-close', 14));
        }
        bar.appendChild(tabEl);
        if (tab === current) requestAnimationFrame(() => tabEl.scrollIntoView({ block: 'nearest', inline: 'nearest' }));
    });

    bar.appendChild(iconButton('plus', 'New Tab', 'tab-add', 16));
}

function marker(className, iconName, title) {
    const el = document.createElement('span');
    el.className = className;
    el.appendChild(icon(iconName, 12));
    setLabel(el, title);
    return el;
}

function selectTab(tabId) {
    const sess = state.activeSession;
    if (!sess) return;
    if (getActiveTab(sess)?.id === tabId) {
        focusActiveTerminal();
        return;
    }
    setActiveTab(sess, tabId);
    attachToSession(sess.id);
}

function cycleTab(step) {
    const sess = state.activeSession;
    const index = sess.tabs.indexOf(getActiveTab(sess));
    selectTab(sess.tabs[(index + step + sess.tabs.length) % sess.tabs.length].id);
}

// showTab refreshes from the daemon and switches this window to tabId.
async function showTab(sessionId, tabId) {
    await refreshSessions();
    const sess = state.activeSession;
    if (!sess || sess.id !== sessionId) return;
    setActiveTab(sess, tabId);
    attachToSession(sess.id);
}

async function createTab() {
    const sess = state.activeSession;
    if (!sess) return;
    try {
        const result = await apiPost('/api/sessions/tabs/create', {
            sessionId: sess.id,
            // The new tab runs the same shell in the same folder as this pane.
            sourcePaneId: state.activePaneId || getActiveTab(sess)?.activePaneId || '',
            cols: 80,
            rows: 24
        });
        await showTab(sess.id, result.tabId);
    } catch (e) {
        showToast('Failed to create tab: ' + (e.message || e), 'error');
    }
}

async function closeTab(tabId) {
    const sess = state.activeSession;
    if (!sess) return;
    const index = sess.tabs.findIndex(t => t.id === tabId);
    if (index === -1) return;
    const label = tabLabel(sess.tabs[index], index);
    const confirmed = await showConfirm('Close Tab', `Close "${label}" and all of its terminals?`, { danger: true, confirmLabel: 'Close' });
    if (!confirmed) return;
    try {
        await apiPost('/api/sessions/tabs/close', { sessionId: sess.id, tabId });
        await refreshSessions();
        if (state.activeSession) attachToSession(state.activeSession.id);
    } catch (e) {
        showToast('Failed to close tab: ' + (e.message || e), 'error');
    }
}

// movePane asks the daemon to relocate a pane and follows it to its tab. The
// pane's process keeps running.
async function movePane(paneId, destination) {
    const sess = state.activeSession;
    if (!sess) return;
    try {
        const result = await apiPost('/api/sessions/tabs/move-pane', { sessionId: sess.id, paneId, ...destination });
        await showTab(sess.id, result.tabId);
        showToast('Pane moved', 'success');
    } catch (e) {
        showToast('Failed to move pane: ' + (e.message || e), 'error');
    }
}

// An empty targetTabId means a new tab.
export function movePaneToTab(paneId, targetTabId) {
    return movePane(paneId, { targetTabId });
}

export function movePaneBeside(paneId, targetPaneId, side) {
    return movePane(paneId, { targetPaneId, side });
}

function startRenaming(tabEl) {
    const sess = state.activeSession;
    const tabId = tabEl.dataset.tabId;
    const tab = sess?.tabs.find(t => t.id === tabId);
    const label = tabEl.querySelector('.tab-label');
    if (!tab || !label || editingTabName) return;
    editingTabName = true;
    tabEl.draggable = false; // allow selecting text inside the input

    const input = document.createElement('input');
    input.className = 'tab-name-input';
    input.maxLength = 256;
    input.value = label.textContent;
    label.replaceWith(input);
    input.focus();
    input.select();

    let cancelled = false;
    let endedByKey = false; // a click elsewhere keeps the focus it moved
    input.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter' && e.key !== 'Escape') return;
        e.preventDefault();
        cancelled = e.key === 'Escape';
        endedByKey = true;
        input.blur();
    });
    input.addEventListener('blur', async () => {
        editingTabName = false;
        const name = input.value.trim();
        // An untouched default label must not become a fixed name.
        if (!cancelled && name !== label.textContent) {
            try {
                await apiPost('/api/sessions/tabs/rename', { sessionId: sess.id, tabId, name });
                await refreshSessions();
            } catch (e) {
                showToast('Failed to rename tab: ' + (e.message || e), 'error');
            }
        }
        renderTabBar();
        if (endedByKey) focusActiveTerminal();
    });
}

function clearDropMarks(bar) {
    bar.querySelectorAll('.tab-drop-before, .tab-drop-after, .tab-drop-pane')
        .forEach(el => el.classList.remove('tab-drop-before', 'tab-drop-after', 'tab-drop-pane'));
}

// dropPosition returns the tab under the pointer and whether the drop lands
// after it. Dropping on the empty part of the bar means "after the last tab".
function dropPosition(bar, e) {
    const over = e.target.closest('.tab');
    if (!over) {
        const tabs = bar.querySelectorAll('.tab');
        return { tabEl: tabs[tabs.length - 1], after: true };
    }
    const rect = over.getBoundingClientRect();
    return { tabEl: over, after: e.clientX > rect.left + rect.width / 2 };
}

async function reorderTab(tabId, targetId, after) {
    const sess = state.activeSession;
    if (!sess || tabId === targetId) return;
    const ids = sess.tabs.map(t => t.id).filter(id => id !== tabId);
    const index = ids.indexOf(targetId) + (after ? 1 : 0);
    try {
        await apiPost('/api/sessions/tabs/reorder', { sessionId: sess.id, tabId, index });
        await refreshSessions();
    } catch (e) {
        showToast('Failed to move tab: ' + (e.message || e), 'error');
    }
}

export function initTabEvents() {
    const bar = document.getElementById('tab-bar');
    if (!bar) return;

    // Delegated: selecting a tab rebuilds the bar, so per-tab listeners would
    // miss the second click of a double-click.
    bar.addEventListener('click', (e) => {
        if (e.target.closest('.tab-add')) {
            createTab();
            return;
        }
        const tabEl = e.target.closest('.tab');
        if (!tabEl || e.target.closest('.tab-name-input')) return;
        if (e.target.closest('.tab-close')) closeTab(tabEl.dataset.tabId);
        else selectTab(tabEl.dataset.tabId);
    });
    // Middle click closes, like in a browser. Its mousedown would start the
    // browser's automatic scrolling.
    bar.addEventListener('mousedown', (e) => {
        if (e.button === 1) e.preventDefault();
    });
    bar.addEventListener('auxclick', (e) => {
        const tabEl = e.target.closest('.tab');
        if (e.button === 1 && tabEl && state.activeSession?.tabs.length > 1) closeTab(tabEl.dataset.tabId);
    });
    // The wheel scrolls a bar with more tabs than fit.
    bar.addEventListener('wheel', (e) => {
        if (!e.deltaX) bar.scrollLeft += e.deltaY;
    }, { passive: true });
    bar.addEventListener('dblclick', (e) => {
        const tabEl = e.target.closest('.tab');
        if (tabEl && !e.target.closest('.tab-close')) startRenaming(tabEl);
    });

    bar.addEventListener('dragstart', (e) => {
        const tabEl = e.target.closest('.tab');
        if (!tabEl) return;
        draggedTabId = tabEl.dataset.tabId;
        // A private type only, so a terminal never accepts the drop as text.
        e.dataTransfer.effectAllowed = 'move';
        e.dataTransfer.setData(TAB_DRAG_TYPE, draggedTabId);
    });
    bar.addEventListener('dragover', (e) => {
        if (e.dataTransfer.types.includes(PANE_DRAG_TYPE)) {
            const target = e.target.closest('.tab:not(.active), .tab-add');
            clearDropMarks(bar);
            if (!target) return;
            e.preventDefault();
            target.classList.add('tab-drop-pane');
            return;
        }
        if (!draggedTabId) return;
        e.preventDefault();
        clearDropMarks(bar);
        const { tabEl, after } = dropPosition(bar, e);
        tabEl?.classList.add(after ? 'tab-drop-after' : 'tab-drop-before');
    });
    bar.addEventListener('dragleave', (e) => {
        if (!bar.contains(e.relatedTarget)) clearDropMarks(bar);
    });
    bar.addEventListener('drop', (e) => {
        const paneId = e.dataTransfer.getData(PANE_DRAG_TYPE);
        if (paneId) {
            const target = e.target.closest('.tab:not(.active), .tab-add');
            clearDropMarks(bar);
            if (!target) return;
            e.preventDefault();
            endPaneDrag();
            movePaneToTab(paneId, target.dataset.tabId || '');
            return;
        }
        if (!draggedTabId) return;
        e.preventDefault();
        const tabId = draggedTabId;
        const { tabEl, after } = dropPosition(bar, e);
        draggedTabId = null;
        clearDropMarks(bar);
        if (tabEl) reorderTab(tabId, tabEl.dataset.tabId, after);
    });
    bar.addEventListener('dragend', () => {
        draggedTabId = null;
        clearDropMarks(bar);
        renderTabBar();
        focusActiveTerminal();
    });

    // Ctrl+Tab / Ctrl+Shift+Tab: capture phase so the terminal never sees it.
    // With a single tab the key is left to the program in the terminal.
    window.addEventListener('keydown', (e) => {
        if (e.key !== 'Tab' || !e.ctrlKey || e.altKey || e.metaKey) return;
        if (!state.activeSession || state.activeSession.tabs.length < 2) return;
        if (document.querySelector('.modal:not(.hidden)')) return;
        e.preventDefault();
        e.stopPropagation();
        cycleTab(e.shiftKey ? -1 : 1);
    }, true);
}
