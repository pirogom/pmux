// Shared application state
export const state = {
    serverPort: 4799,
    serverToken: '',
    activeSession: null,
    activePaneId: null,
    sessions: [],
    profiles: [],
    profileFolders: [],
    detectedPresets: [],
    activePanesMap: new Map(), // paneId -> { term, ws, element }
    currentGitPollInterval: 3,
    // Client-side view state: sessionId -> [paneId] of panes hidden from the
    // layout. Hiding a pane never touches its process or connection; it is
    // only skipped when rendering the split layout.
    hiddenPanes: {},
    // Client-side view state: sessionId -> { id, index } of the tab this
    // window is looking at.
    activeTabs: {},
    // tabId -> { paneId, leaves } of the pane filling that tab.
    zoomed: {}
};

const ACTIVE_TABS_KEY = 'pmux_active_tabs';

try {
    const saved = JSON.parse(localStorage.getItem(ACTIVE_TABS_KEY) || '{}');
    if (saved && typeof saved === 'object') state.activeTabs = saved;
} catch (e) {
    // Corrupt/blocked localStorage: start on the first tab.
}

export function saveActiveTabs() {
    try {
        localStorage.setItem(ACTIVE_TABS_KEY, JSON.stringify(state.activeTabs));
    } catch (e) {
        // ignore quota/storage errors
    }
}

export function setActiveTab(sess, tabId) {
    const index = sess.tabs.findIndex(t => t.id === tabId);
    state.activeTabs[sess.id] = { id: tabId, index: Math.max(0, index) };
    saveActiveTabs();
}

// getActiveTab returns the tab this window shows. When that tab is gone (closed
// here or by another client, or its last pane exited) the tab now at the same
// position takes over.
export function getActiveTab(sess) {
    if (!sess || !sess.tabs || sess.tabs.length === 0) return null;
    const entry = state.activeTabs[sess.id];
    if (entry) {
        const index = sess.tabs.findIndex(t => t.id === entry.id);
        if (index !== -1) {
            entry.index = index;
            return sess.tabs[index];
        }
    }
    const fallback = sess.tabs[Math.min(entry ? entry.index : 0, sess.tabs.length - 1)];
    setActiveTab(sess, fallback.id);
    return fallback;
}

export function layoutLeafIds(node, out = []) {
    if (!node) return out;
    if (node.id) out.push(node.id);
    else (node.children || []).forEach(child => layoutLeafIds(child, out));
    return out;
}

export function findTabByPane(sess, paneId) {
    if (!sess || !sess.tabs) return null;
    return sess.tabs.find(t => layoutLeafIds(t.layout).includes(paneId)) || null;
}

export function getActiveWorkDir() {
    if (!state.activePaneId) return '';
    const paneInfo = state.activePanesMap.get(state.activePaneId);
    return paneInfo ? paneInfo.workDir : '';
}
