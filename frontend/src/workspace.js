import '@xterm/xterm/css/xterm.css';
import { Terminal } from '@xterm/xterm';
import { WebglAddon } from '@xterm/addon-webgl';
import sshWhiteIcon from './assets/images/ssh-white.svg';
import { state } from './state.js';
import { dom, addClick } from './dom.js';
import { apiGet, apiPost, serverWsUrl } from './api.js';
import { showToast, showConfirm, fallbackCopyTextToClipboard } from './ui.js';
import { reflowAllPanes, applyViewportClip, sendViewportResize, measureViewport } from './viewport.js';
import { openSSHManager } from './ssh.js';
import { closeTodoModal } from './todo.js';
import { forceGitStatusRefresh, openWorkFolder } from './git.js';

// --- Session Management ---

export async function refreshSessions() {
    try {
        // Query central daemon server REST API first to guarantee 0.01s real-time multi-client sync
        try {
            state.sessions = await apiGet('/api/sessions');
        } catch (e) {
            if (window.go && window.go.main && window.go.main.App && window.go.main.App.GetSessions) {
                state.sessions = await window.go.main.App.GetSessions();
            } else {
                throw e;
            }
        }
        pruneHiddenPanes(null);

        if (state.activeSession) {
            const updatedActiveSess = state.sessions.find(s => s.id === state.activeSession.id);
            if (updatedActiveSess) {
                state.activeSession = updatedActiveSess;
                if (!isEditingSessionTitle) {
                    setSessionTitle(state.activeSession.name);
                }
            } else {
                // The active session no longer exists; never keep a stale
                // pointer (it would make later layout comparisons lie).
                state.activeSession = null;
                state.activePaneId = null;
                if (state.sessions.length > 0) {
                    attachToSession(state.sessions[0].id);
                } else {
                    showEmptyState();
                }
            }
        } else if (state.sessions.length > 0) {
            attachToSession(state.sessions[0].id);
        }

        renderSessionList();
        updateHiddenPanesToolbar();
    } catch (e) {
        console.error('Failed to refresh sessions:', e);
    }
}

export function renderSessionList() {
    dom.sessionListEl.innerHTML = '';
    if (!state.sessions || state.sessions.length === 0) {
        const emptyLi = document.createElement('li');
        emptyLi.textContent = 'No sessions';
        emptyLi.style.color = 'var(--text-muted)';
        emptyLi.style.cursor = 'default';
        dom.sessionListEl.appendChild(emptyLi);
        return;
    }

    state.sessions.forEach(sess => {
        const li = document.createElement('li');
        li.title = sess.name;
        // Build the row with DOM APIs: session names are user-controlled and
        // may be set by another client, so they must never be parsed as HTML.
        const label = document.createElement('span');
        label.textContent = `💻 ${sess.name}`;
        const delBtn = document.createElement('button');
        delBtn.className = 'icon-btn-small del-btn';
        delBtn.title = 'Close Session';
        delBtn.textContent = '✖';
        li.appendChild(label);
        li.appendChild(delBtn);
        if (state.activeSession && state.activeSession.id === sess.id) {
            li.classList.add('active');
        }
        li.addEventListener('click', () => attachToSession(sess.id));
        delBtn.addEventListener('click', async (e) => {
            e.stopPropagation();
            await closeSession(sess.id, sess.name);
        });
        dom.sessionListEl.appendChild(li);
    });
}

async function closeSession(sessionId, sessionName) {
    const confirmed = await showConfirm('Close Session', `Are you sure you want to close "${sessionName}"?`);
    if (!confirmed) return;

    try {
        if (window.go && window.go.main && window.go.main.App && window.go.main.App.CloseSession) {
            await window.go.main.App.CloseSession(sessionId);
        } else {
            await apiPost('/api/sessions/close-session', { sessionId });
        }

        // Clean active panes map for closed session
        const sess = state.sessions.find(s => s.id === sessionId);
        if (sess && sess.panes) {
            Object.keys(sess.panes).forEach(paneId => disposePane(paneId));
        }

        if (state.activeSession && state.activeSession.id === sessionId) {
            state.activeSession = null;
            state.activePaneId = null;
            dismissMovePaneMenu();
            closeHiddenDropdown();
            dom.terminalWorkspaceEl.innerHTML = '';
            dom.emptyStateEl.style.display = 'flex';
            dom.activeSessionTitleEl.textContent = 'No Active Session';
            if (dom.btnRenameSessionEl) dom.btnRenameSessionEl.classList.add('hidden');
            if (dom.btnOpenWorkFolderEl) dom.btnOpenWorkFolderEl.classList.add('hidden');
            if (dom.btnRefreshSessionPanesEl) dom.btnRefreshSessionPanesEl.classList.add('hidden');
            updateHiddenPanesToolbar();
        }

        await refreshSessions();
        showToast(`Closed session: ${sessionName}`, 'success');
    } catch (e) {
        showToast(`Failed to close session: ${e.message || e}`, 'error');
    }
}

function generateSessionName(profName) {
    const baseName = profName;
    const existingNames = state.sessions.map(s => s.name);

    if (!existingNames.includes(baseName)) {
        return baseName;
    }

    let num = 2;
    while (existingNames.includes(`${baseName} #${num}`)) {
        num++;
    }
    return `${baseName} #${num}`;
}

export function setSessionTitle(name) {
    if (!dom.activeSessionTitleEl) return;
    dom.activeSessionTitleEl.textContent = name;
    dom.activeSessionTitleEl.title = name;
    dom.activeSessionTitleEl.scrollLeft = 0;
}

let isEditingSessionTitle = false;

export function startEditingSessionTitle() {
    if (!state.activeSession || isEditingSessionTitle) return;
    isEditingSessionTitle = true;
    dom.activeSessionTitleEl.contentEditable = "true";
    dom.activeSessionTitleEl.focus();

    try {
        const range = document.createRange();
        range.selectNodeContents(dom.activeSessionTitleEl);
        const sel = window.getSelection();
        sel.removeAllRanges();
        sel.addRange(range);
    } catch (e) {}
}

export async function finishEditingSessionTitle(commit = true) {
    if (!isEditingSessionTitle) return;
    isEditingSessionTitle = false;
    dom.activeSessionTitleEl.contentEditable = "false";
    dom.activeSessionTitleEl.scrollLeft = 0;

    if (!state.activeSession) return;

    const rawText = dom.activeSessionTitleEl.innerText || dom.activeSessionTitleEl.textContent || '';
    let newName = rawText.replace(/\u00a0/g, ' ').replace(/[\r\n]+/g, ' ').trim();
    if (newName.length > 256) {
        newName = newName.slice(0, 256).trim();
    }
    if (!commit || !newName || newName === state.activeSession.name) {
        setSessionTitle(state.activeSession.name);
        return;
    }

    try {
        if (window.go && window.go.main && window.go.main.App && window.go.main.App.RenameSession) {
            await window.go.main.App.RenameSession(state.activeSession.id, newName);
        } else {
            await apiPost('/api/sessions/rename', { sessionId: state.activeSession.id, newName });
        }
        state.activeSession.name = newName;
        setSessionTitle(newName);
        await refreshSessions();
        showToast(`Session renamed to "${newName}"`, 'info');
    } catch (e) {
        setSessionTitle(state.activeSession ? state.activeSession.name : 'No Active Session');
        showToast('Failed to rename session: ' + (e.message || e), 'error');
    }
}

export async function createSessionFromProfile(prof) {
    try {
        const sessionName = generateSessionName(prof.name);
        const req = {
            profileId: prof.id || prof.name,
            name: sessionName,
            command: prof.command,
            args: prof.args || [],
            workDir: prof.workDir || '',
            cols: 100,
            rows: 30
        };

        let data = null;
        if (window.go && window.go.main && window.go.main.App && window.go.main.App.CreateSession) {
            data = await window.go.main.App.CreateSession(req);
        } else {
            data = await apiPost('/api/sessions', req);
        }

        await refreshSessions();
        if (data && data.session) {
            attachToSession(data.session.id);
            showToast(`Started session: ${sessionName}`, 'success');
        }
    } catch (e) {
        showToast(`Failed to create session: ${e.message || e}`, 'error');
    }
}

// disposePane releases everything a pane owns: the socket (without triggering
// auto-reconnect), the xterm instance (including its WebGL context) and the DOM
// element. Forgetting term.dispose() leaks WebGL contexts until rendering
// breaks after enough pane open/close cycles.
function disposePane(paneId) {
    const entry = state.activePanesMap.get(paneId);
    if (!entry) return;
    state.activePanesMap.delete(paneId);
    try {
        if (entry.ws) {
            entry.ws.onclose = null; // Prevent reconnect
            entry.ws.close();
        }
    } catch (e) {}
    try {
        if (entry.term) entry.term.dispose();
    } catch (e) {}
    try {
        if (entry.element) entry.element.remove();
    } catch (e) {}
}

function cleanupOrphanPanes() {
    // Collect all valid pane IDs across all active sessions
    const validPaneIds = new Set();
    state.sessions.forEach(s => {
        if (s && s.panes) {
            Object.keys(s.panes).forEach(id => validPaneIds.add(id));
        }
    });

    state.activePanesMap.forEach((entry, paneId) => {
        if (!validPaneIds.has(paneId)) {
            disposePane(paneId);
        }
    });
}

export function showEmptyState() {
    state.activeSession = null;
    state.activePaneId = null;
    // No session remains, so every cached terminal can be released.
    [...state.activePanesMap.keys()].forEach(disposePane);
    closeTodoModal();
    dismissMovePaneMenu();
    closeHiddenDropdown();
    setSessionTitle('No Active Session');
    if (dom.btnRenameSessionEl) dom.btnRenameSessionEl.classList.add('hidden');
    if (dom.btnOpenWorkFolderEl) dom.btnOpenWorkFolderEl.classList.add('hidden');
    if (dom.btnRefreshSessionPanesEl) dom.btnRefreshSessionPanesEl.classList.add('hidden');
    if (dom.terminalWorkspaceEl) dom.terminalWorkspaceEl.innerHTML = '';
    if (dom.emptyStateEl) dom.emptyStateEl.style.display = 'flex';
    updateHiddenPanesToolbar();
    renderSessionList();
    forceGitStatusRefresh();
}

export async function attachToSession(sessionId) {
    const sess = state.sessions.find(s => s.id === sessionId);
    if (!sess) {
        if (state.sessions.length > 0) {
            attachToSession(state.sessions[0].id);
        } else {
            showEmptyState();
        }
        return;
    }

    state.activeSession = sess;
    closeTodoModal();
    setSessionTitle(sess.name);
    if (dom.btnRenameSessionEl) dom.btnRenameSessionEl.classList.remove('hidden');
    if (dom.btnOpenWorkFolderEl) dom.btnOpenWorkFolderEl.classList.remove('hidden');
    if (dom.btnRefreshSessionPanesEl) dom.btnRefreshSessionPanesEl.classList.remove('hidden');
    renderSessionList();

    // Cleanup any deleted/orphan panes from activePanesMap (across all sessions)
    cleanupOrphanPanes();
    pruneHiddenPanes(sess);

    // Render Terminal Grid layout. Restore the user's splitter ratios when the
    // layout shape has not changed since they were saved.
    applySavedLayoutRatios(sess);
    dom.terminalWorkspaceEl.innerHTML = '';
    dom.emptyStateEl.style.display = 'none';

    const layoutContainer = renderLayoutTree(sess.layout, sess);
    dom.terminalWorkspaceEl.appendChild(layoutContainer || createAllPanesHiddenPlaceholder(sess));
    dismissMovePaneMenu();
    closeHiddenDropdown();
    updateHiddenPanesToolbar();

    // Set focus to active pane. If the server's active pane is hidden in this
    // client, fall back to the first visible pane so the workspace always
    // keeps a focused terminal (the server-side active pane is not changed —
    // other clients may still be viewing it).
    let focusPaneId = sess.activePaneId;
    if (focusPaneId && isPaneHidden(sess.id, focusPaneId)) {
        focusPaneId = findNextVisiblePaneId(sess, null);
    }
    if (focusPaneId && state.activePanesMap.has(focusPaneId)) {
        setActivePane(focusPaneId, false);
    } else {
        // No focusable pane (e.g. all panes hidden): still refresh git status
        // for the newly attached session.
        forceGitStatusRefresh();
    }
    
    // Coordinated reflow pass to calculate layout and synchronize ConPTY geometry
    requestAnimationFrame(() => {
        reflowAllPanes(true, false);
    });
}

// --- Layout Tree & Splitters ---

const LAYOUT_RATIOS_KEY = 'pmux_layout_ratios';

// layoutSignature identifies a layout shape (directions + pane IDs) so saved
// splitter ratios are only restored when the tree still has the same shape.
export function layoutSignature(node) {
    if (!node) return '';
    if (node.id) return `L:${node.id}`;
    const children = (node.children || []).map(layoutSignature).join(',');
    return `B:${node.direction || ''}[${children}]`;
}

function collectBranchRatios(node, out = []) {
    if (!node || node.id) return out;
    out.push(typeof node.ratio === 'number' && node.ratio > 0 ? node.ratio : 1);
    (node.children || []).forEach(child => collectBranchRatios(child, out));
    return out;
}

function applyBranchRatios(node, ratios, cursor) {
    if (!node || node.id) return;
    const ratio = ratios[cursor.i++];
    if (typeof ratio === 'number' && ratio > 0 && ratio <= 1) {
        node.ratio = ratio;
    }
    (node.children || []).forEach(child => applyBranchRatios(child, ratios, cursor));
}

function applySavedLayoutRatios(sess) {
    if (!sess || !sess.layout) return;
    try {
        const all = JSON.parse(localStorage.getItem(LAYOUT_RATIOS_KEY) || '{}');
        const saved = all[sess.id];
        if (!saved || saved.sig !== layoutSignature(sess.layout) || !Array.isArray(saved.ratios)) {
            return;
        }
        applyBranchRatios(sess.layout, saved.ratios, { i: 0 });
    } catch (e) {
        // Corrupt/blocked localStorage must never break rendering.
    }
}

function saveLayoutRatios(sess) {
    if (!sess || !sess.layout || !sess.id) return;
    try {
        const all = JSON.parse(localStorage.getItem(LAYOUT_RATIOS_KEY) || '{}');
        all[sess.id] = {
            sig: layoutSignature(sess.layout),
            ratios: collectBranchRatios(sess.layout)
        };
        localStorage.setItem(LAYOUT_RATIOS_KEY, JSON.stringify(all));
    } catch (e) {
        // ignore quota/storage errors
    }
}

// --- Hidden Panes (client-side view state) ---
//
// Hiding a pane is a per-client display preference: the pane's process and
// WebSocket connection stay alive, it is only skipped when rendering the
// layout tree, so the remaining panes expand to fill its area. Restoring the
// pane re-renders the split layout exactly as before. The state is kept in
// localStorage per session id so it survives session switches and app
// restarts; pane ids are only meaningful while the daemon session exists, so
// stale ids are pruned whenever sessions are refreshed or attached.

const HIDDEN_PANES_KEY = 'pmux_hidden_panes';

function loadHiddenPanes() {
    try {
        const all = JSON.parse(localStorage.getItem(HIDDEN_PANES_KEY) || '{}');
        state.hiddenPanes = (all && typeof all === 'object' && !Array.isArray(all)) ? all : {};
    } catch (e) {
        state.hiddenPanes = {};
    }
}

function saveHiddenPanes() {
    try {
        localStorage.setItem(HIDDEN_PANES_KEY, JSON.stringify(state.hiddenPanes));
    } catch (e) {
        // ignore quota/storage errors
    }
}

function getHiddenPaneIds(sessionId) {
    return (state.hiddenPanes && state.hiddenPanes[sessionId]) || [];
}

function isPaneHidden(sessionId, paneId) {
    return getHiddenPaneIds(sessionId).indexOf(paneId) !== -1;
}

function addHiddenPane(sessionId, paneId) {
    const list = state.hiddenPanes[sessionId] || (state.hiddenPanes[sessionId] = []);
    if (list.indexOf(paneId) === -1) list.push(paneId);
}

function removeHiddenPane(sessionId, paneId) {
    const list = state.hiddenPanes[sessionId];
    if (!list) return;
    const idx = list.indexOf(paneId);
    if (idx !== -1) list.splice(idx, 1);
    if (list.length === 0) delete state.hiddenPanes[sessionId];
}

// pruneHiddenPanes drops hidden-pane bookkeeping for sessions (and, when sess
// is given, panes of that session) that no longer exist — closed sessions,
// closed panes or a restarted daemon.
function pruneHiddenPanes(sess) {
    let changed = false;
    const validSessionIds = new Set((state.sessions || []).map(s => s.id));
    Object.keys(state.hiddenPanes || {}).forEach(sid => {
        if (!validSessionIds.has(sid)) {
            delete state.hiddenPanes[sid];
            changed = true;
            return;
        }
        if (sess && sid === sess.id && sess.panes) {
            const before = state.hiddenPanes[sid].length;
            state.hiddenPanes[sid] = state.hiddenPanes[sid].filter(pid => !!sess.panes[pid]);
            if (state.hiddenPanes[sid].length !== before) changed = true;
            if (state.hiddenPanes[sid].length === 0) {
                delete state.hiddenPanes[sid];
            }
        }
    });
    if (changed) saveHiddenPanes();
}

loadHiddenPanes();

function renderLayoutTree(node, sess, isRoot = true, fillParent = false) {
    if (!node) return null;

    if (node.id) {
        // Leaf Node -> Terminal Pane (hidden panes are skipped entirely)
        if (isPaneHidden(sess.id, node.id)) return null;

        const paneEl = document.createElement('div');
        paneEl.className = 'pane-element';
        paneEl.id = `pane-box-${node.id}`;
        if (isRoot || fillParent) {
            paneEl.style.flex = '1 1 100%';
            paneEl.style.height = '100%';
            paneEl.style.width = '100%';
        } else {
            paneEl.style.flex = `${node.ratio || 1} 1 0%`;
        }
        paneEl.addEventListener('click', () => {
            setActivePane(node.id);
        });

        // Drag & drop: dropping this pane onto another pane exchanges their
        // layout positions. Only the dedicated toolbar handle starts a drag,
        // so normal terminal text selection is never affected.
        paneEl.addEventListener('dragover', (e) => {
            if (!paneDragSourceId || paneDragSourceId === node.id) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = 'move';
            paneEl.classList.add('drag-over');
        });
        paneEl.addEventListener('dragleave', () => {
            paneEl.classList.remove('drag-over');
        });
        paneEl.addEventListener('drop', (e) => {
            e.preventDefault();
            paneEl.classList.remove('drag-over');
            const srcId = paneDragSourceId || (e.dataTransfer ? e.dataTransfer.getData('text/plain') : '');
            if (srcId && srcId !== node.id && sess.panes[srcId]) {
                swapPanes(srcId, node.id);
            }
        });

        const paneData = sess.panes[node.id];
        if (paneData) {
            initXtermPane(paneEl, paneData);
        }

        // Pane Extension Toolbar (Visible ONLY when Ctrl key is pressed)
        const paneToolbar = document.createElement('div');
        paneToolbar.className = 'pane-toolbar';

        // Drag Handle (drag onto another pane to swap positions)
        const dragHandle = document.createElement('span');
        dragHandle.className = 'pane-drag-handle';
        dragHandle.textContent = '⠿';
        dragHandle.title = 'Drag onto another pane to swap positions';
        dragHandle.draggable = true;
        dragHandle.addEventListener('dragstart', (e) => {
            paneDragSourceId = node.id;
            paneEl.classList.add('drag-source');
            document.body.classList.add('pane-drag-active');
            if (e.dataTransfer) {
                e.dataTransfer.effectAllowed = 'move';
                e.dataTransfer.setData('text/plain', node.id);
            }
        });
        dragHandle.addEventListener('dragend', () => {
            paneDragSourceId = null;
            paneEl.classList.remove('drag-source');
            document.body.classList.remove('pane-drag-active');
            document.querySelectorAll('.pane-element.drag-over').forEach(el => el.classList.remove('drag-over'));
        });
        paneToolbar.appendChild(dragHandle);

        const sshToolbarBtn = document.createElement('button');
        sshToolbarBtn.className = 'pane-toolbar-btn';
        sshToolbarBtn.title = 'SSH Manager (Ctrl + Click)';
        const sshToolbarImg = document.createElement('img');
        sshToolbarImg.src = sshWhiteIcon;
        sshToolbarImg.alt = 'SSH';
        sshToolbarBtn.appendChild(sshToolbarImg);
        sshToolbarBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            if (!e.ctrlKey && !document.body.classList.contains('ctrl-pressed')) {
                return;
            }
            openSSHManager(sess.id, node.id);
        });
        paneToolbar.appendChild(sshToolbarBtn);

        // Hide Pane Button (Visible and enabled ONLY when Ctrl key is pressed)
        const hideBtn = document.createElement('button');
        hideBtn.className = 'pane-toolbar-btn pane-btn-text';
        hideBtn.textContent = '➖';
        hideBtn.title = 'Hide Pane (Ctrl + Click)';
        hideBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            if (!e.ctrlKey && !document.body.classList.contains('ctrl-pressed')) {
                return;
            }
            hidePane(node.id);
        });
        paneToolbar.appendChild(hideBtn);

        // Move Pane Button (Visible and enabled ONLY when Ctrl key is pressed)
        const moveBtn = document.createElement('button');
        moveBtn.className = 'pane-toolbar-btn pane-btn-text';
        moveBtn.textContent = '✥';
        moveBtn.title = 'Move Pane (Ctrl + Click)';
        moveBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            if (!e.ctrlKey && !document.body.classList.contains('ctrl-pressed')) {
                return;
            }
            openMovePaneMenu(node.id, moveBtn);
        });
        paneToolbar.appendChild(moveBtn);
        paneEl.appendChild(paneToolbar);

        // Close Pane Button (Visible and enabled ONLY when Ctrl key is pressed)
        const closeBtn = document.createElement('button');
        closeBtn.className = 'pane-close-btn';
        closeBtn.textContent = '✖';
        closeBtn.title = 'Close Terminal (Ctrl + Click)';
        closeBtn.addEventListener('click', async (e) => {
            e.stopPropagation();
            if (!e.ctrlKey && !document.body.classList.contains('ctrl-pressed')) {
                return;
            }
            const confirmed = await showConfirm('Close Terminal', 'Are you sure you want to close this terminal pane?');
            if (confirmed) {
                await closePane(sess.id, node.id);
            }
        });
        paneEl.appendChild(closeBtn);

        return paneEl;
    }

    // Branch Node -> Split Container. Hidden leaves are excluded; a branch
    // left with a single visible child collapses so that child fills the
    // branch's whole area (restoring the pane re-expands the split).
    const visibleChildren = (node.children || []).filter(c => !(c.id && isPaneHidden(sess.id, c.id)));
    if (visibleChildren.length === 0) return null;

    const container = document.createElement('div');
    container.className = `pane-container ${node.direction}`;
    if (isRoot || fillParent) {
        container.style.flex = '1 1 100%';
        container.style.height = '100%';
        container.style.width = '100%';
    } else {
        container.style.flex = `${node.ratio || 1} 1 0%`;
    }

    const singleVisible = visibleChildren.length === 1;
    let prevEl = null;
    let prevNode = null;
    visibleChildren.forEach(childNode => {
        const childEl = renderLayoutTree(childNode, sess, false, singleVisible);
        if (!childEl) return; // whole subtree hidden -> skip
        if (prevEl) {
            // Insert Resizable Splitter Handle between visible child nodes
            const splitter = document.createElement('div');
            splitter.className = 'pane-splitter';
            makeSplitterResizable(splitter, container, node.direction, prevNode, childNode);
            container.appendChild(splitter);
        }
        container.appendChild(childEl);
        prevEl = childEl;
        prevNode = childNode;
    });

    if (!prevEl) return null; // every rendered child collapsed
    return container;
}

function makeSplitterResizable(splitter, container, direction, prevNode, nextNode) {
    let startX = 0, startY = 0;
    let prevStartSize = 0, nextStartSize = 0;

    const onMouseDown = (e) => {
        e.preventDefault();
        e.stopPropagation();

        splitter.classList.add('dragging');
        startX = e.clientX;
        startY = e.clientY;

        const prevEl = splitter.previousElementSibling;
        const nextEl = splitter.nextElementSibling;
        if (!prevEl || !nextEl) return;

        const isVertical = (direction === 'vertical'); // Left-Right split
        prevStartSize = isVertical ? prevEl.getBoundingClientRect().width : prevEl.getBoundingClientRect().height;
        nextStartSize = isVertical ? nextEl.getBoundingClientRect().width : nextEl.getBoundingClientRect().height;
        const totalSize = prevStartSize + nextStartSize;

        const onMouseMove = (moveEvent) => {
            const delta = isVertical ? (moveEvent.clientX - startX) : (moveEvent.clientY - startY);
            let newPrevSize = prevStartSize + delta;
            let newNextSize = nextStartSize - delta;

            if (newPrevSize < 40) newPrevSize = 40;
            if (newNextSize < 40) newNextSize = 40;

            const prevRatio = newPrevSize / totalSize;
            const nextRatio = newNextSize / totalSize;

            prevEl.style.flex = `${prevRatio} 1 0%`;
            nextEl.style.flex = `${nextRatio} 1 0%`;

            prevNode.ratio = prevRatio;
            nextNode.ratio = nextRatio;

            // Trigger xterm fit reflow while dragging
            reflowAllPanes();
        };

        const onMouseUp = () => {
            splitter.classList.remove('dragging');
            window.removeEventListener('mousemove', onMouseMove);
            window.removeEventListener('mouseup', onMouseUp);

            saveLayoutRatios(state.activeSession);
            reflowAllPanes();
        };

        window.addEventListener('mousemove', onMouseMove);
        window.addEventListener('mouseup', onMouseUp);
    };

    splitter.addEventListener('mousedown', onMouseDown);
}

// --- Hide / Restore / Swap Panes ---

// describePane returns a short human label for a pane (its work folder name,
// falling back to the launch command) used in the hidden-panes list.
function describePane(pane) {
    if (!pane) return 'Pane';
    const wd = pane.workDir || '';
    if (wd) {
        const parts = wd.split(/[\\/]+/).filter(Boolean);
        if (parts.length > 0) return parts[parts.length - 1];
    }
    return pane.command || 'Pane';
}

// findNextVisiblePaneId returns the first visible pane in layout order
// (excluding excludeId), or null when no visible pane remains.
function findNextVisiblePaneId(sess, excludeId) {
    const ids = [];
    const walk = (node) => {
        if (!node || ids.length > 0) return;
        if (node.id) {
            if (node.id !== excludeId && !isPaneHidden(sess.id, node.id)) ids.push(node.id);
            return;
        }
        (node.children || []).forEach(walk);
    };
    walk(sess.layout);
    return ids.length > 0 ? ids[0] : null;
}

// rerenderActiveLayout re-renders only the terminal workspace (layout tree +
// hidden-panes state) without the side effects of a full session attach.
function rerenderActiveLayout() {
    const sess = state.activeSession;
    if (!sess) return;
    dismissMovePaneMenu();
    dom.terminalWorkspaceEl.innerHTML = '';
    const layoutContainer = renderLayoutTree(sess.layout, sess);
    dom.terminalWorkspaceEl.appendChild(layoutContainer || createAllPanesHiddenPlaceholder(sess));
    updateHiddenPanesToolbar();
    if (state.activePaneId) {
        setActivePane(state.activePaneId, false);
    }
    requestAnimationFrame(() => {
        reflowAllPanes(true, false);
    });
}

function hidePane(paneId) {
    const sess = state.activeSession;
    if (!sess || !sess.panes || !sess.panes[paneId]) return;
    if (isPaneHidden(sess.id, paneId)) return;

    addHiddenPane(sess.id, paneId);
    saveHiddenPanes();

    // If the hidden pane held focus, move focus to the next visible pane so
    // the workspace never loses its active terminal.
    if (state.activePaneId === paneId) {
        const nextId = findNextVisiblePaneId(sess, paneId);
        if (nextId) {
            sess.activePaneId = nextId;
            setActivePane(nextId, true);
        } else {
            state.activePaneId = null;
        }
    }

    rerenderActiveLayout();
    showToast('Pane hidden — restore it from the ▣ Hidden button in the toolbar.', 'info');
}

function restorePane(paneId) {
    const sess = state.activeSession;
    if (!sess) return;
    removeHiddenPane(sess.id, paneId);
    saveHiddenPanes();
    rerenderActiveLayout();
}

function restoreAllPanes() {
    const sess = state.activeSession;
    if (!sess) return;
    delete state.hiddenPanes[sess.id];
    saveHiddenPanes();
    rerenderActiveLayout();
}

// collectVisibleLeafIds appends the ids of all visible leaf panes under node
// in layout order.
function collectVisibleLeafIds(node, sess, out) {
    if (!node) return out;
    if (node.id) {
        if (!isPaneHidden(sess.id, node.id)) out.push(node.id);
        return out;
    }
    (node.children || []).forEach(child => collectVisibleLeafIds(child, sess, out));
    return out;
}

// swapPanes exchanges the layout positions of two panes through the daemon.
// Pane processes keep running; only their places in the split layout swap.
async function swapPanes(paneId, targetId) {
    const sess = state.activeSession;
    if (!sess) return;

    try {
        if (window.go && window.go.main && window.go.main.App && window.go.main.App.SwapPane) {
            await window.go.main.App.SwapPane({ sessionId: sess.id, paneId, targetPaneId: targetId });
        } else {
            await apiPost('/api/sessions/swap-pane', { sessionId: sess.id, paneId, targetPaneId: targetId });
        }

        await refreshSessions();
        if (state.activeSession) {
            attachToSession(state.activeSession.id);
        }
        showToast('Pane moved', 'success');
    } catch (e) {
        showToast('Failed to move pane: ' + (e.message || e), 'error');
    }
}

// computePanePositions maps every pane id in the layout to a human-readable
// position label built from the split tree ("left", "right", "right-top",
// "left-bottom", ...), so the move menu can show exactly where a pane sits.
function computePanePositions(sess) {
    const positions = new Map();
    const walk = (node, prefix) => {
        if (!node) return;
        if (node.id) {
            positions.set(node.id, prefix || 'center');
            return;
        }
        const labels = node.direction === 'horizontal' ? ['top', 'bottom'] : ['left', 'right'];
        (node.children || []).forEach((child, i) => {
            const label = labels[i] || String(i + 1);
            walk(child, prefix ? `${prefix}-${label}` : label);
        });
    };
    walk(sess.layout, '');
    return positions;
}

// --- Move Pane Menu / Drag & Drop ---
//
// paneDragSourceId tracks the pane currently being dragged by its toolbar
// handle; dropping it onto another pane exchanges their layout positions
// (same daemon API the ✥ move menu uses). closeMovePaneMenuFn dismisses the
// open move menu — it lists every other visible pane together with its layout
// position, so the user picks the exact target position instead of guessing
// what an automatic swap would do.

let paneDragSourceId = null;
let closeMovePaneMenuFn = null;

function dismissMovePaneMenu() {
    if (closeMovePaneMenuFn) closeMovePaneMenuFn();
}

function openMovePaneMenu(paneId, anchorBtn) {
    dismissMovePaneMenu();
    const sess = state.activeSession;
    if (!sess || !sess.panes) return;

    const positions = computePanePositions(sess);
    // Targets in layout order: every other pane that exists in the layout and
    // is visible in this client (hidden panes cannot be moved to visibly).
    const orderedVisible = collectVisibleLeafIds(sess.layout, sess, []);
    const targets = orderedVisible.filter(id => id !== paneId && !!sess.panes[id]);

    const menu = document.createElement('div');
    menu.className = 'move-pane-menu';

    const header = document.createElement('div');
    header.className = 'move-pane-menu-header';
    const srcLabel = describePane(sess.panes[paneId]);
    const srcPos = positions.get(paneId) || '?';
    header.textContent = `Move "${srcLabel}" (${srcPos}) to:`;
    menu.appendChild(header);

    if (targets.length === 0) {
        const empty = document.createElement('div');
        empty.className = 'move-pane-menu-empty';
        empty.textContent = 'No other visible pane to move to';
        menu.appendChild(empty);
    } else {
        targets.forEach(targetId => {
            const item = document.createElement('button');
            item.className = 'move-pane-menu-item';
            item.type = 'button';

            const posEl = document.createElement('span');
            posEl.className = 'move-pane-menu-pos';
            posEl.textContent = positions.get(targetId) || '?';

            const labelEl = document.createElement('span');
            labelEl.className = 'move-pane-menu-label';
            labelEl.textContent = describePane(sess.panes[targetId]);
            labelEl.title = sess.panes[targetId].workDir || sess.panes[targetId].command || targetId;

            item.appendChild(posEl);
            item.appendChild(labelEl);
            item.addEventListener('click', () => {
                dismissMovePaneMenu();
                swapPanes(paneId, targetId);
            });
            menu.appendChild(item);
        });
    }

    // Anchor the menu below its toolbar button, clamped inside the workspace.
    dom.terminalWorkspaceEl.appendChild(menu);
    const wsRect = dom.terminalWorkspaceEl.getBoundingClientRect();
    const btnRect = anchorBtn.getBoundingClientRect();
    const menuRect = menu.getBoundingClientRect();
    let left = btnRect.left - wsRect.left;
    let top = btnRect.bottom - wsRect.top + 4;
    left = Math.max(4, Math.min(left, wsRect.width - menuRect.width - 4));
    // Flip above the anchor when the menu would overflow the workspace bottom.
    if (top + menuRect.height > wsRect.height - 4 && btnRect.top - wsRect.top - menuRect.height - 4 > 0) {
        top = btnRect.top - wsRect.top - menuRect.height - 4;
    }
    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;

    const onDocMouseDown = (e) => {
        if (!menu.contains(e.target)) dismissMovePaneMenu();
    };
    const onKeyDown = (e) => {
        if (e.key === 'Escape') dismissMovePaneMenu();
    };
    // Attach after the opening click has finished propagating.
    setTimeout(() => document.addEventListener('mousedown', onDocMouseDown), 0);
    document.addEventListener('keydown', onKeyDown);

    closeMovePaneMenuFn = () => {
        document.removeEventListener('mousedown', onDocMouseDown);
        document.removeEventListener('keydown', onKeyDown);
        menu.remove();
        closeMovePaneMenuFn = null;
    };
}

// createAllPanesHiddenPlaceholder is shown when every pane of the session is
// hidden, so the workspace never looks broken.
function createAllPanesHiddenPlaceholder(sess) {
    const ph = document.createElement('div');
    ph.className = 'all-panes-hidden';
    const msg = document.createElement('div');
    msg.className = 'all-panes-hidden-message';
    msg.textContent = 'All panes in this session are hidden.';
    const btn = document.createElement('button');
    btn.className = 'btn btn-primary';
    btn.textContent = 'Show all panes';
    btn.addEventListener('click', () => restoreAllPanes());
    ph.appendChild(msg);
    ph.appendChild(btn);
    return ph;
}

// --- Hidden Panes Toolbar Dropdown ---
//
// The top toolbar "▣ Hidden" button carries a count badge and opens a small
// dropdown listing the hidden panes of the active session, so restoring them
// never covers terminal content (the previous bottom bar did).

let hiddenDropdownEl = null;

function getActiveHiddenPaneIds() {
    const sess = state.activeSession;
    if (!sess || !sess.panes) return [];
    return getHiddenPaneIds(sess.id).filter(pid => !!sess.panes[pid]);
}

// updateHiddenPanesToolbar refreshes the badge count and the open dropdown.
function updateHiddenPanesToolbar() {
    const count = getActiveHiddenPaneIds().length;
    if (dom.hiddenBtnBadgeEl) {
        dom.hiddenBtnBadgeEl.textContent = String(count);
        dom.hiddenBtnBadgeEl.classList.toggle('hidden', count === 0);
    }
    if (hiddenDropdownEl) {
        renderHiddenDropdownContent();
    }
}

function renderHiddenDropdownContent() {
    if (!hiddenDropdownEl) return;
    hiddenDropdownEl.innerHTML = '';

    const header = document.createElement('div');
    header.className = 'hidden-dropdown-header';
    header.textContent = 'Hidden Panes';
    hiddenDropdownEl.appendChild(header);

    const sess = state.activeSession;
    const hiddenIds = getActiveHiddenPaneIds();

    if (!sess) {
        const empty = document.createElement('div');
        empty.className = 'hidden-dropdown-empty';
        empty.textContent = 'No active session';
        hiddenDropdownEl.appendChild(empty);
        return;
    }
    if (hiddenIds.length === 0) {
        const empty = document.createElement('div');
        empty.className = 'hidden-dropdown-empty';
        empty.textContent = 'No hidden panes';
        hiddenDropdownEl.appendChild(empty);
        return;
    }

    hiddenIds.forEach(paneId => {
        const pane = sess.panes[paneId];
        const row = document.createElement('div');
        row.className = 'hidden-pane-row';

        const label = document.createElement('span');
        label.className = 'hidden-pane-label';
        label.textContent = describePane(pane);
        label.title = (pane && (pane.workDir || pane.command)) || paneId;

        const showBtn = document.createElement('button');
        showBtn.className = 'hidden-pane-show-btn';
        showBtn.textContent = 'Show';
        showBtn.title = 'Show this pane again';
        showBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            restorePane(paneId);
        });

        row.appendChild(label);
        row.appendChild(showBtn);
        hiddenDropdownEl.appendChild(row);
    });

    if (hiddenIds.length > 1) {
        const showAllBtn = document.createElement('button');
        showAllBtn.className = 'hidden-pane-show-all-btn';
        showAllBtn.textContent = 'Show all';
        showAllBtn.title = 'Show all hidden panes';
        showAllBtn.addEventListener('click', () => restoreAllPanes());
        hiddenDropdownEl.appendChild(showAllBtn);
    }
}

function closeHiddenDropdown() {
    if (!hiddenDropdownEl) return;
    document.removeEventListener('mousedown', onHiddenDropdownOutside, true);
    document.removeEventListener('keydown', onHiddenDropdownKey);
    hiddenDropdownEl.remove();
    hiddenDropdownEl = null;
}

function onHiddenDropdownOutside(e) {
    if (!hiddenDropdownEl) return;
    if (hiddenDropdownEl.contains(e.target)) return;
    if (dom.btnToggleHiddenPanesEl && dom.btnToggleHiddenPanesEl.contains(e.target)) return; // toggle handles it
    closeHiddenDropdown();
}

function onHiddenDropdownKey(e) {
    if (e.key === 'Escape') closeHiddenDropdown();
}

function toggleHiddenPanesDropdown() {
    if (hiddenDropdownEl) {
        closeHiddenDropdown();
        return;
    }
    hiddenDropdownEl = document.createElement('div');
    hiddenDropdownEl.className = 'hidden-dropdown';
    renderHiddenDropdownContent();
    document.body.appendChild(hiddenDropdownEl);

    // Anchor below the toolbar button, right-aligned with it.
    const btn = dom.btnToggleHiddenPanesEl;
    if (btn) {
        const r = btn.getBoundingClientRect();
        hiddenDropdownEl.style.top = `${r.bottom + 6}px`;
        hiddenDropdownEl.style.right = `${Math.max(8, window.innerWidth - r.right)}px`;
    }

    setTimeout(() => document.addEventListener('mousedown', onHiddenDropdownOutside, true), 0);
    document.addEventListener('keydown', onHiddenDropdownKey);
}

function initCollapsibleSidebarSections() {
    const headerSessions = document.getElementById('header-sessions');
    const sectionSessions = document.getElementById('section-sessions');
    const headerProfiles = document.getElementById('header-profiles');
    const sectionProfiles = document.getElementById('section-profiles');
    const btnAddProfile = document.getElementById('btn-add-profile');
    const btnAddFolder = document.getElementById('btn-add-folder');

    const updateSectionsExpandState = () => {
        if (sectionProfiles && sectionSessions) {
            if (sectionProfiles.classList.contains('collapsed')) {
                sectionSessions.classList.add('expand-fill');
            } else {
                sectionSessions.classList.remove('expand-fill');
            }
            if (sectionSessions.classList.contains('collapsed')) {
                sectionProfiles.classList.add('expand-fill');
            } else {
                sectionProfiles.classList.remove('expand-fill');
            }
        }
    };

    // Restore saved collapse states from localStorage
    if (localStorage.getItem('pmux_sessions_collapsed') === 'true' && sectionSessions) {
        sectionSessions.classList.add('collapsed');
    }
    if (localStorage.getItem('pmux_profiles_collapsed') === 'true' && sectionProfiles) {
        sectionProfiles.classList.add('collapsed');
    }
    updateSectionsExpandState();

    if (headerSessions && sectionSessions) {
        headerSessions.addEventListener('click', () => {
            sectionSessions.classList.toggle('collapsed');
            localStorage.setItem('pmux_sessions_collapsed', sectionSessions.classList.contains('collapsed'));
            updateSectionsExpandState();
        });
    }

    if (headerProfiles && sectionProfiles) {
        headerProfiles.addEventListener('click', () => {
            sectionProfiles.classList.toggle('collapsed');
            localStorage.setItem('pmux_profiles_collapsed', sectionProfiles.classList.contains('collapsed'));
            updateSectionsExpandState();
        });
    }

    // Prevent Add Profile button click from triggering section toggle
    if (btnAddProfile) {
        btnAddProfile.addEventListener('click', (e) => {
            e.stopPropagation();
        });
    }

    // Prevent Add Folder button click from triggering section toggle
    if (btnAddFolder) {
        btnAddFolder.addEventListener('click', (e) => {
            e.stopPropagation();
        });
    }
}

function initSidebarResizer() {
    const sidebar = document.getElementById('sidebar');
    const resizer = document.getElementById('sidebar-resizer');
    if (!sidebar || !resizer) return;

    const MIN_WIDTH = 160;
    const MAX_WIDTH = 600;

    // Load saved width
    const savedWidth = localStorage.getItem('pmux_sidebar_width');
    if (savedWidth && !sidebar.classList.contains('collapsed')) {
        const parsed = parseInt(savedWidth, 10);
        if (!isNaN(parsed) && parsed >= MIN_WIDTH && parsed <= MAX_WIDTH) {
            sidebar.style.width = `${parsed}px`;
        }
    }

    let startX = 0;
    let startWidth = 0;

    resizer.addEventListener('mousedown', (e) => {
        if (sidebar.classList.contains('collapsed')) return;
        e.preventDefault();
        startX = e.clientX;
        startWidth = sidebar.getBoundingClientRect().width;

        sidebar.classList.add('resizing');
        resizer.classList.add('dragging');
        document.body.classList.add('resizing-sidebar');

        const onMouseMove = (moveEvent) => {
            const deltaX = moveEvent.clientX - startX;
            let newWidth = startWidth + deltaX;
            if (newWidth < MIN_WIDTH) newWidth = MIN_WIDTH;
            if (newWidth > MAX_WIDTH) newWidth = MAX_WIDTH;

            sidebar.style.width = `${newWidth}px`;
            reflowAllPanes();
        };

        const onMouseUp = () => {
            sidebar.classList.remove('resizing');
            resizer.classList.remove('dragging');
            document.body.classList.remove('resizing-sidebar');

            window.removeEventListener('mousemove', onMouseMove);
            window.removeEventListener('mouseup', onMouseUp);

            const finalWidth = sidebar.getBoundingClientRect().width;
            localStorage.setItem('pmux_sidebar_width', finalWidth);
            reflowAllPanes();
        };

        window.addEventListener('mousemove', onMouseMove);
        window.addEventListener('mouseup', onMouseUp);
    });
}

// --- Terminal Panes ---

function initXtermPane(containerEl, paneData) {
    if (state.activePanesMap.has(paneData.id)) {
        // Re-attach existing term element
        const existing = state.activePanesMap.get(paneData.id);
        containerEl.appendChild(existing.element);
        try {
            if (existing.term) {
                existing.term.refresh(0, existing.term.rows - 1);
            }
        } catch(e) {}
        return;
    }

    const termBox = document.createElement('div');
    termBox.className = 'xterm-instance';
    containerEl.appendChild(termBox);

    const viewportBadge = document.createElement('div');
    viewportBadge.className = 'viewport-badge';
    termBox.appendChild(viewportBadge);

    const term = new Terminal({
        fontFamily: '"Cascadia Code", "Fira Code", Consolas, monospace',
        fontSize: 14,
        theme: {
            background: '#0d0e11',
            foreground: '#abb2bf',
            cursor: '#528bff'
        },
        cursorBlink: true,
        alternateScroll: true,
        allowProposedApi: true
    });

    term.open(termBox);

    try {
        const webglAddon = new WebglAddon();
        webglAddon.onContextLoss(() => {
            webglAddon.dispose();
        });
        term.loadAddon(webglAddon);
    } catch (e) {
        // WebGL fallback to DOM renderer
    }

    setTimeout(() => {
        try {
            term.focus();
        } catch (e) {}
    }, 100);

    // WebSocket connection to ConPTY stream with 3-retry 1s-delay management
    let retryCount = 0;
    let hasEverConnected = false;
    let isReconnecting = false;
    // Number of term.write() calls still being rendered. A counter (rather
    // than a boolean) keeps auto-reply suppression active while writes overlap.
    let pendingWrites = 0;
    let isReplayingHistory = true;

    // Detect terminal internal auto-responses (e.g. OSC 10/11/4 color queries, DSR cursor reports, DECRQM mode reports)
    const isTerminalQueryResponse = (str) => {
        if (!str || typeof str !== 'string') return false;
        // OSC 10/11/4 color query responses: \x1b]10;rgb:..., \x1b]11;rgb:..., \x1b]4;0;rgb:...
        if (str.startsWith('\x1b]10;') || str.startsWith('\x1b]11;') || str.startsWith('\x1b]4;') || str.includes(';rgb:')) {
            return true;
        }
        // DSR cursor position reports: \x1b[1;1R or \x1b[row;colR
        if (/^\x1b\[\d+;\d+R$/.test(str)) {
            return true;
        }
        // DECRQM mode reports: \x1b[?1016;2$y, \x1b[?2004;2$y, etc.
        if (/^\x1b\[\?\d+;\d+\$y$/.test(str)) {
            return true;
        }
        // Device Attributes: \x1b[?1;2c, \x1b[>0;...c
        if (/^\x1b\[(\?|>)\d+.*c$/.test(str)) {
            return true;
        }
        return false;
    };

    const connectPaneWS = () => {
        const wsUrl = serverWsUrl(`/ws/pane/${paneData.id}`);
        const ws = new WebSocket(wsUrl);

        if (state.activePanesMap.has(paneData.id)) {
            state.activePanesMap.get(paneData.id).ws = ws;
        }

        // Ask the daemon for a ConPTY full redraw so the visible screen
        // converges to the authoritative screen state (same code path as the
        // manual Refresh button).
        const requestRedraw = () => {
            const paneEntry = state.activePanesMap.get(paneData.id) || { term, ws, element: termBox };
            const vp = measureViewport(paneEntry);
            if (ws.readyState === WebSocket.OPEN && vp) {
                ws.send(JSON.stringify({ type: 'redraw', cols: vp.cols, rows: vp.rows }));
            }
        };

        ws.onopen = () => {
            // On (re)connect the xterm buffer may still hold the previous
            // screen. Replaying the history buffer on top of stale state
            // diverges for incremental TUI updates (claude, vim, ...), so
            // start from a clean terminal before any replay/redraw arrives.
            try { term.reset(); } catch (e) {}

            console.log(`WebSocket connected to pane ${paneData.id} at ${wsUrl}`);
            isReplayingHistory = true;
            // The server sends an explicit history-end control frame; this
            // timer is only a safety net for an older daemon that never sends
            // it. Request the convergence redraw there too, otherwise an old
            // daemon would never recover from a divergent replay.
            setTimeout(() => {
                if (isReplayingHistory) {
                    isReplayingHistory = false;
                    requestRedraw();
                }
            }, 2500);

            if (isReconnecting) {
                showToast('Terminal connection restored', 'success');
                isReconnecting = false;
            }
            hasEverConnected = true;
            retryCount = 0; // Reset retry count on successful connection
            setTimeout(() => {
                try {
                    term.focus();
                    // Report this client's own viewport size so the server can
                    // compute the pane's canonical (largest) size. The terminal
                    // buffer itself is sized by the pane-size control message.
                    const paneEntry = state.activePanesMap.get(paneData.id) || { term, ws, element: termBox };
                    sendViewportResize(paneEntry, true);
                } catch (e) {}
            }, 100);
        };

        ws.binaryType = 'arraybuffer';

        const safeTermWrite = (data) => {
            pendingWrites++;
            try {
                term.write(data, () => {
                    pendingWrites = Math.max(0, pendingWrites - 1);
                });
            } catch (e) {
                pendingWrites = Math.max(0, pendingWrites - 1);
            }
        };

        ws.onmessage = (event) => {
            if (typeof event.data === 'string') {
                // Text frames are JSON control messages (e.g. pane-size);
                // terminal data is always sent as binary frames.
                try {
                    const msg = JSON.parse(event.data);
                    if (msg && msg.type === 'history-end') {
                        isReplayingHistory = false;
                        // Ask the daemon for a ConPTY full redraw so the
                        // visible screen converges to the authoritative screen
                        // state. This clears ghosting left by the history
                        // replay.
                        requestRedraw();
                        return;
                    }
                    if (msg && msg.type === 'pane-size') {
                        if (msg.cols >= 10 && msg.rows >= 3 && (msg.cols !== term.cols || msg.rows !== term.rows)) {
                            term.resize(msg.cols, msg.rows);
                        }
                        applyViewportClip(termBox, term);
                        // Re-report this client's viewport now that the
                        // canonical size is known. A freshly attached client's
                        // earlier onopen report may have been skipped because
                        // the layout/renderer was not ready yet — without this,
                        // the server would never learn the client's real size
                        // (canonical stays stale until a manual refresh).
                        sendViewportResize(state.activePanesMap.get(paneData.id) || { term, ws, element: termBox }, true);
                        return;
                    }
                } catch (e) {}
                // Fallback: raw text terminal data
                safeTermWrite(event.data);
            } else if (event.data instanceof ArrayBuffer) {
                safeTermWrite(new Uint8Array(event.data));
            } else if (event.data instanceof Blob) {
                event.data.text().then(text => {
                    if (text) safeTermWrite(text);
                });
            }
        };

        ws.onerror = (e) => {
            console.warn(`WebSocket connection error for pane ${paneData.id}:`, e);
        };

        ws.onclose = (event) => {
            // 1. If normal closure (code 1000 or 1001), do not retry
            if (event && (event.code === 1000 || event.code === 1001)) {
                return;
            }

            // 2. Check if pane still exists in active workspace
            if (!state.activePanesMap.has(paneData.id)) {
                return; // Pane was closed manually, do not retry
            }

            // 3. If WebSocket NEVER successfully connected, this is an initial connect failure (not a dropped active session).
            // Do NOT trigger reconnect toasts or loops during initial startup / dead pane rendering.
            if (!hasEverConnected) {
                console.warn(`Initial WebSocket connection failed for pane ${paneData.id}. Will not auto-reconnect.`);
                return;
            }

            // 4. WebSocket was previously established and dropped unexpectedly -> auto-reconnect
            isReconnecting = true;
            if (retryCount < 3) {
                retryCount++;
                showToast(`Terminal connection lost. Reconnecting (${retryCount}/3)...`, 'info');
                setTimeout(() => {
                    if (state.activePanesMap.has(paneData.id)) {
                        connectPaneWS();
                    }
                }, 1000);
            } else {
                showToast('Failed to reconnect to terminal pane after 3 retries.', 'error');
                isReconnecting = false;
            }
        };

        return ws;
    };

    const ws = connectPaneWS();

    let inputBatchBuf = '';
    let inputBatchTimer = null;

    const flushInputBatch = () => {
        if (!inputBatchBuf) return;
        const toSend = inputBatchBuf;
        inputBatchBuf = '';
        if (inputBatchTimer) {
            clearTimeout(inputBatchTimer);
            inputBatchTimer = null;
        }
        const paneEntry = state.activePanesMap.get(paneData.id);
        const currentWS = paneEntry ? paneEntry.ws : ws;
        if (currentWS && currentWS.readyState === WebSocket.OPEN) {
            currentWS.send(JSON.stringify({ type: 'input', data: toSend }));
        }
    };

    term.onData((data) => {
        // Prevent xterm.js auto-replies (e.g. OSC color responses, cursor position reports)
        // generated during history replay or server output rendering from echoing back to the shell stdin.
        if (pendingWrites > 0 || isReplayingHistory) {
            if (isTerminalQueryResponse(data)) {
                return;
            }
        }
        inputBatchBuf += data;
        if (!inputBatchTimer) {
            inputBatchTimer = setTimeout(flushInputBatch, 4);
        }
    });

    term.attachCustomKeyEventHandler((event) => {
        if (event.type === 'keydown') {
            const isCtrlC = (event.ctrlKey || event.metaKey) && event.code === 'KeyC';
            const isCtrlV = (event.ctrlKey || event.metaKey) && event.code === 'KeyV';

            if (isCtrlC) {
                if (term.hasSelection()) {
                    const selection = term.getSelection();
                    if (selection && selection.length > 0) {
                        if (navigator.clipboard && navigator.clipboard.writeText) {
                            navigator.clipboard.writeText(selection).then(() => {
                                showToast('Copied to clipboard', 'info');
                            }).catch(() => {
                                fallbackCopyTextToClipboard(selection);
                            });
                        } else {
                            fallbackCopyTextToClipboard(selection);
                        }
                        return false;
                    }
                }
                return true;
            }

            // Alt + V: Send literal ^V (\x16, Literal Next / Visual Block) to terminal backend
            if (event.altKey && !event.ctrlKey && !event.metaKey && event.code === 'KeyV') {
                event.preventDefault();
                flushInputBatch();
                const paneEntry = state.activePanesMap.get(paneData.id);
                const currentWS = paneEntry ? paneEntry.ws : ws;
                if (currentWS && currentWS.readyState === WebSocket.OPEN) {
                    currentWS.send(JSON.stringify({ type: 'input', data: '\x16' }));
                }
                return false;
            }

            if (isCtrlV) {
                // Ctrl + V & Shift + Ctrl + V: Prevent xterm from sending raw \x16 to backend,
                // allowing browser native 'paste' event to handle clipboard paste smoothly.
                return false;
            }
        }
        return true;
    });

    // Buffer size changes only via the server's pane-size control message
    // (never by the container), so onResize just refreshes the viewport clip.
    term.onResize(() => {
        applyViewportClip(termBox, term);
    });

    state.activePanesMap.set(paneData.id, {
        term,
        ws,
        element: termBox,
        viewportCols: 0,
        viewportRows: 0,
        workDir: paneData.workDir,
        command: paneData.command,
        args: paneData.args
    });
}

async function closePane(sessionId, paneId) {
    try {
        if (window.go && window.go.main && window.go.main.App && window.go.main.App.ClosePane) {
            await window.go.main.App.ClosePane(sessionId, paneId);
        } else {
            await apiPost('/api/sessions/close-pane', { sessionId, paneId });
        }
        
        disposePane(paneId);

        await refreshSessions();
        if (state.activeSession) {
            attachToSession(state.activeSession.id);
        } else {
            dom.terminalWorkspaceEl.innerHTML = '';
            dom.emptyStateEl.style.display = 'flex';
        }
        showToast('Pane closed', 'info');
    } catch (e) {
        showToast('Failed to close pane: ' + (e.message || e), 'error');
    }
}

export function setActivePane(paneId, notifyServer = true) {
    const prevPaneId = state.activePaneId;
    state.activePaneId = paneId;
    document.querySelectorAll('.pane-element').forEach(el => el.classList.remove('active'));
    const box = document.getElementById(`pane-box-${paneId}`);
    if (box) box.classList.add('active');

    if (state.activePanesMap.has(paneId)) {
        const p = state.activePanesMap.get(paneId);
        p.term.focus();
    }
    // Re-selecting the same pane (e.g. when re-attaching to the active
    // session after a layout change) must not clear the Git panel; the git
    // module itself detects when the work dir actually changed.
    if (prevPaneId !== paneId) {
        forceGitStatusRefresh();
    }

    if (notifyServer && state.activeSession) {
        apiPost('/api/sessions/active-pane', { sessionId: state.activeSession.id, paneId }).catch(() => {});
    }
}

export async function splitCurrentPane(direction) {
    if (!state.activeSession || !state.activePaneId) return;

    const parentPaneData = state.activeSession.panes ? state.activeSession.panes[state.activePaneId] : null;
    const currentPane = state.activePanesMap.get(state.activePaneId);
    const fallbackProf = state.profiles[0] || state.detectedPresets[0] || { command: 'cmd.exe', args: [] };

    const command = (parentPaneData && parentPaneData.command) 
        ? parentPaneData.command 
        : (currentPane && currentPane.command) 
            ? currentPane.command 
            : fallbackProf.command;

    const args = (parentPaneData && parentPaneData.args) 
        ? parentPaneData.args 
        : (currentPane && currentPane.args) 
            ? currentPane.args 
            : (fallbackProf.args || []);

    const workDir = currentPane ? currentPane.workDir : (parentPaneData ? parentPaneData.workDir : '');

    const req = {
        sessionId: state.activeSession.id,
        parentPaneId: state.activePaneId,
        direction: direction,
        command: command,
        args: args,
        workDir: workDir,
        cols: 80,
        rows: 24
    };

    try {
        let newPane = null;
        if (window.go && window.go.main && window.go.main.App && window.go.main.App.SplitPane) {
            newPane = await window.go.main.App.SplitPane(req);
        } else {
            newPane = await apiPost('/api/sessions/split', req);
        }

        await refreshSessions();
        if (newPane && newPane.id) {
            attachToSession(state.activeSession.id);
            setActivePane(newPane.id);
            reflowAllPanes();
            showToast('Pane split successfully', 'success');
        }
    } catch (e) {
        showToast('Failed to split pane: ' + (e.message || e), 'error');
    }
}

export function initWorkspaceEvents() {
    // Ctrl key tracking for terminal pane close button visibility/activation
    const updateCtrlState = (isCtrl) => {
        document.body.classList.toggle('ctrl-pressed', isCtrl);
    };

    window.addEventListener('keydown', (e) => {
        if (e.key === 'Control' || e.ctrlKey) {
            updateCtrlState(true);
        }
    }, true);

    window.addEventListener('keyup', (e) => {
        if (e.key === 'Control' || !e.ctrlKey) {
            updateCtrlState(false);
        }
    }, true);

    window.addEventListener('mousemove', (e) => {
        updateCtrlState(e.ctrlKey);
    }, true);

    window.addEventListener('blur', () => {
        updateCtrlState(false);
    });

    // Automatically sync and refresh terminal panes when window gains focus or becomes visible
    window.addEventListener('focus', () => {
        setTimeout(() => reflowAllPanes(true, false), 60);
    });

    document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'visible') {
            setTimeout(() => reflowAllPanes(true, false), 100);
        }
    });

    window.addEventListener('resize', () => {
        reflowAllPanes(true, false);
    });

    const sidebarEl = document.getElementById('sidebar');
    const btnToggleTop = document.getElementById('btn-toggle-sidebar-top');
    if (btnToggleTop && sidebarEl) {
        btnToggleTop.addEventListener('click', () => {
            sidebarEl.classList.toggle('collapsed');
            const isCollapsed = sidebarEl.classList.contains('collapsed');
            btnToggleTop.textContent = isCollapsed ? '▶' : '◀';
            if (!isCollapsed) {
                const savedWidth = localStorage.getItem('pmux_sidebar_width');
                if (savedWidth) {
                    const parsed = parseInt(savedWidth, 10);
                    if (!isNaN(parsed) && parsed >= 160 && parsed <= 600) {
                        sidebarEl.style.width = `${parsed}px`;
                    }
                }
            }
            
            // Dispatch resize to adjust xterm.js terminal viewport
            setTimeout(() => {
                reflowAllPanes();
                window.dispatchEvent(new Event('resize'));
            }, 220);
        });
    }

    initSidebarResizer();
    initCollapsibleSidebarSections();

    addClick('btn-split-v', () => {
        if (state.activeSession && state.activePaneId) {
            splitCurrentPane('vertical');
        } else {
            showToast('No active pane to split', 'error');
        }
    });

    addClick('btn-split-h', () => {
        if (state.activeSession && state.activePaneId) {
            splitCurrentPane('horizontal');
        } else {
            showToast('No active pane to split', 'error');
        }
    });

    addClick('btn-toggle-hidden-panes', () => {
        toggleHiddenPanesDropdown();
    });

    addClick('btn-rename-session', () => startEditingSessionTitle());
    addClick('btn-open-work-folder', () => openWorkFolder());
    addClick('btn-refresh-session-panes', () => {
        if (!state.activeSession) return;
        reflowAllPanes(true, true);
        setTimeout(() => reflowAllPanes(true, true), 60);
        showToast('Session panes refreshed', 'info');
    });

    if (dom.activeSessionTitleEl) {
        dom.activeSessionTitleEl.addEventListener('click', () => startEditingSessionTitle());
        dom.activeSessionTitleEl.addEventListener('input', () => {
            const raw = dom.activeSessionTitleEl.innerText || dom.activeSessionTitleEl.textContent || '';
            if (raw.length > 256) {
                const trimmed = raw.slice(0, 256);
                dom.activeSessionTitleEl.textContent = trimmed;
                try {
                    const range = document.createRange();
                    range.selectNodeContents(dom.activeSessionTitleEl);
                    range.collapse(false);
                    const sel = window.getSelection();
                    sel.removeAllRanges();
                    sel.addRange(range);
                } catch (e) {}
            }
        });
        dom.activeSessionTitleEl.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') {
                e.preventDefault();
                dom.activeSessionTitleEl.blur();
            } else if (e.key === 'Escape') {
                finishEditingSessionTitle(false);
            }
        });
        dom.activeSessionTitleEl.addEventListener('blur', () => finishEditingSessionTitle(true));
    }

    addClick('btn-refresh-sessions', refreshSessions);
}
