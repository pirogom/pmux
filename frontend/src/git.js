import { state, getActiveWorkDir } from './state.js';
import { dom, addClick } from './dom.js';
import { apiGet, apiPost, isWails } from './api.js';
import { showToast } from './ui.js';

let gitPollTimer = null;

const GIT_LOG_PAGE_SIZE = 30;

const gitLogState = {
    workDir: '',
    commits: [],
    nextCursor: '',
    hasMore: false,
    headHash: '',
    loading: false,
    error: false,
    observer: null,
};
let gitLogRequestSeq = 0;
let gitLogForceReload = false;

let gitLogFlags = new Set();
let gitLogFlagsWorkDir = '';
let gitLogFlagsSeq = 0;
// Serialize flag saves so rapid toggles cannot race and let an older snapshot
// overwrite a newer one.
let gitFlagSaveChain = Promise.resolve();

const COPY_ICON_SVG = '<svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="5.5" y="5.5" width="8" height="8" rx="1.5"></rect><path d="M10.5 5.5V4a1.5 1.5 0 0 0-1.5-1.5H4A1.5 1.5 0 0 0 2.5 4v5A1.5 1.5 0 0 0 4 10.5h1.5"></path></svg>';
const CHECK_ICON_SVG = '<svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3.5 8.5 6.5 11.5 12.5 4.5"></path></svg>';
const FLAG_ICON_SVG = '<svg viewBox="0 0 16 16" width="12" height="12" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3.5 2.5v11"></path><path class="git-flag-cloth" d="M3.5 3h8l-2 3 2 3h-8"></path></svg>';

function clearGitLogState() {
    gitLogRequestSeq++;
    gitLogFlagsSeq++;
    gitLogState.workDir = '';
    gitLogState.commits = [];
    gitLogState.nextCursor = '';
    gitLogState.hasMore = false;
    gitLogState.headHash = '';
    gitLogState.loading = false;
    gitLogState.error = false;
    gitLogFlags = new Set();
    gitLogFlagsWorkDir = '';
    if (gitLogState.observer) gitLogState.observer.disconnect();
}

export function startGitPollTimer(seconds) {
    if (gitPollTimer) {
        clearInterval(gitPollTimer);
    }
    const sec = parseInt(seconds, 10) || 3;
    gitPollTimer = setInterval(updateGitStatus, sec * 1000);
}

export function applyGitPollInterval(interval) {
    const sec = parseInt(interval, 10);
    if (!sec || sec < 1 || sec === state.currentGitPollInterval) return;
    state.currentGitPollInterval = sec;
    const pollSelectEl = document.getElementById('git-poll-interval-select');
    if (pollSelectEl) pollSelectEl.value = String(sec);
    startGitPollTimer(sec);
}

// Git Status Collapsible Floating Panel & Resizer
function initGitPanelResizer() {
    const resizer = document.getElementById('git-panel-resizer');
    if (!resizer || !dom.gitPanelEl) return;

    let isResizing = false;

    resizer.addEventListener('mousedown', (e) => {
        isResizing = true;
        resizer.classList.add('dragging');
        document.body.style.cursor = 'ew-resize';
        document.body.style.userSelect = 'none';
    });

    document.addEventListener('mousemove', (e) => {
        if (!isResizing) return;
        const newWidth = window.innerWidth - e.clientX;
        if (newWidth >= 250 && newWidth <= 1000) {
            dom.gitPanelEl.style.width = `${newWidth}px`;
        }
    });

    document.addEventListener('mouseup', () => {
        if (isResizing) {
            isResizing = false;
            resizer.classList.remove('dragging');
            document.body.style.cursor = '';
            document.body.style.userSelect = '';
        }
    });
}

// Vertical resizer between Changes (top) and History (bottom) sections
const GIT_SPLIT_RATIO_KEY = 'pmux_git_split_ratio';
const GIT_SPLIT_DEFAULT_RATIO = 0.45;
const GIT_SPLIT_MIN_PX = 60;

function initGitSectionResizer() {
    const splitEl = document.getElementById('git-sections-split');
    const changesEl = document.getElementById('git-changes-section');
    const historyEl = document.getElementById('git-history-section');
    const resizer = document.getElementById('git-section-resizer');
    if (!splitEl || !changesEl || !historyEl || !resizer) return;

    const applyRatio = (ratio) => {
        const clamped = Math.min(0.85, Math.max(0.15, ratio));
        changesEl.style.flex = `${clamped} 1 0`;
        historyEl.style.flex = `${1 - clamped} 1 0`;
        return clamped;
    };

    const saveRatio = (ratio) => {
        try {
            localStorage.setItem(GIT_SPLIT_RATIO_KEY, String(ratio));
        } catch (_) {}
    };

    let currentRatio = GIT_SPLIT_DEFAULT_RATIO;
    try {
        const saved = parseFloat(localStorage.getItem(GIT_SPLIT_RATIO_KEY));
        if (!Number.isNaN(saved) && saved >= 0.15 && saved <= 0.85) {
            currentRatio = saved;
        }
    } catch (_) {}
    currentRatio = applyRatio(currentRatio);

    let isResizing = false;

    const stopResize = () => {
        if (!isResizing) return;
        isResizing = false;
        resizer.classList.remove('dragging');
        document.body.style.cursor = '';
        document.body.style.userSelect = '';
        saveRatio(currentRatio);
    };

    resizer.addEventListener('mousedown', (e) => {
        if (e.button !== 0) return;
        e.preventDefault();
        isResizing = true;
        resizer.classList.add('dragging');
        document.body.style.cursor = 'ns-resize';
        document.body.style.userSelect = 'none';
    });

    resizer.addEventListener('dblclick', () => {
        currentRatio = applyRatio(GIT_SPLIT_DEFAULT_RATIO);
        saveRatio(currentRatio);
    });

    document.addEventListener('mousemove', (e) => {
        if (!isResizing) return;
        if (e.buttons === 0) {
            stopResize();
            return;
        }
        const rect = splitEl.getBoundingClientRect();
        const resizerHeight = resizer.offsetHeight || 14;
        const available = rect.height - resizerHeight;
        if (available <= GIT_SPLIT_MIN_PX * 2) return;
        const rawTop = e.clientY - rect.top - resizerHeight / 2;
        const clampedTop = Math.min(available - GIT_SPLIT_MIN_PX, Math.max(GIT_SPLIT_MIN_PX, rawTop));
        currentRatio = applyRatio(clampedTop / available);
    });

    document.addEventListener('mouseup', stopResize);
    window.addEventListener('blur', stopResize);
}

function updateGitButtonBadge(count) {
    const badgeEl = document.getElementById('git-btn-badge');
    if (!badgeEl) return;
    if (count > 0) {
        badgeEl.textContent = count > 99 ? '99+' : count;
        badgeEl.classList.remove('hidden');
    } else {
        badgeEl.classList.add('hidden');
    }
}

async function callOpenWorkFolder(workDir) {
    if (isWails()) return await window.go.main.App.OpenWorkFolder(workDir);
    return await apiPost('/api/sessions/open-work-folder', { workDir });
}

export async function openWorkFolder() {
    if (!state.activeSession) return;
    const workDir = getActiveWorkDir();
    if (!workDir) {
        showToast('No work folder for the active pane', 'error');
        return;
    }
    try {
        await callOpenWorkFolder(workDir);
        showToast(`Opened work folder: ${workDir}`, 'success');
    } catch (e) {
        console.error('Failed to open work folder:', e);
        showToast(`Failed to open work folder: ${workDir}`, 'error');
    }
}

let selectedDiffPath = null;
let selectedCommitHash = null;
// Guards against a slow response for a previously selected file overwriting
// the diff of the file the user just clicked.
let diffRequestSeq = 0;

// Guards against overlapping polls when a repository is slow to inspect.
let gitStatusInFlight = false;
let gitStatusForce = false;
let gitStatusQueued = false;

// Last work dir whose repository data is currently shown in the Git panel.
// Empty when nothing is rendered (e.g. right after a session/pane switch).
let gitRenderedWorkDir = '';

// Guards against a slow branch list response for a previous repo overwriting
// the dropdown of the repo the user just switched to.
let branchRequestSeq = 0;

function setGitPanelLoading(visible) {
    if (dom.gitPanelLoadingEl) dom.gitPanelLoadingEl.classList.toggle('hidden', !visible);
}

// resetGitView clears every piece of repository data shown in the Git panel
// (branch badge, changes, history, branch dropdown, op output and diff/commit
// viewers). Used when the active session/pane changes so the previous repo's
// data is never shown for the newly active one.
function resetGitView() {
    lastGitSignature = '';
    lastBranchListKey = '';
    branchRequestSeq++;
    clearGitLogState();
    closeDiffView();
    selectedDiffPath = null;
    if (dom.gitBranchBadgeEl) {
        dom.gitBranchBadgeEl.textContent = 'Loading…';
        dom.gitBranchBadgeEl.title = '';
    }
    if (dom.gitChangesContainerEl) dom.gitChangesContainerEl.innerHTML = '';
    if (dom.gitLogContainerEl) dom.gitLogContainerEl.innerHTML = '';
    if (dom.gitStagedCountEl) dom.gitStagedCountEl.textContent = '';
    if (dom.gitChangesCountEl) dom.gitChangesCountEl.textContent = '';
    if (dom.gitBranchSelectEl) dom.gitBranchSelectEl.innerHTML = '';
    if (dom.gitOpOutputEl) {
        dom.gitOpOutputEl.textContent = '';
        dom.gitOpOutputEl.classList.add('hidden');
    }
    gitRenderedWorkDir = '';
}

// forceGitStatusRefresh forces the next status update to re-render even when
// the repository state looks unchanged (used after switching session/pane or
// opening the Git panel, where the previous work dir's data must be replaced).
// When the active work dir differs from the one currently rendered, the panel
// is cleared immediately and a loading overlay is shown until fresh data for
// the new repo arrives.
export function forceGitStatusRefresh() {
    lastGitSignature = '';
    lastBranchListKey = '';
    gitStatusForce = true;
    const workDir = getActiveWorkDir();
    const panelVisible = dom.gitPanelEl && !dom.gitPanelEl.classList.contains('hidden');
    if (workDir && workDir !== gitRenderedWorkDir) {
        resetGitView();
        if (panelVisible) setGitPanelLoading(true);
    } else if (!workDir) {
        resetGitView();
        if (panelVisible) setGitPanelLoading(false);
    }
    updateGitStatus();
}
// Last rendered status signature, used to skip redundant DOM rebuilds.
let lastGitSignature = '';
let lastBranchListKey = '';

export async function updateGitStatus() {
    if (!dom.gitPanelEl || document.hidden) return;
    // A forced refresh (e.g. session/pane switch, panel open, refresh button)
    // must never be dropped just because a previous poll is still running for
    // another work dir. Queue it so it runs as soon as the in-flight call ends.
    if (gitStatusInFlight) {
        if (gitStatusForce) gitStatusQueued = true;
        return;
    }
    const workDir = getActiveWorkDir();
    if (!workDir) {
        updateGitButtonBadge(0);
        setGitPanelLoading(false);
        if (!dom.gitPanelEl.classList.contains('hidden')) {
            renderGitEmpty('No active pane.');
        }
        return;
    }

    let res = null;
    let failed = false;
    gitStatusInFlight = true;
    try {
        res = await callGitStatus(workDir);
    } catch (e) {
        console.error('git status failed:', e);
        failed = true;
        updateGitButtonBadge(0);
    } finally {
        gitStatusInFlight = false;
        const rerun = gitStatusQueued;
        gitStatusQueued = false;
        gitStatusForce = false;
        if (rerun) updateGitStatus();
    }

    // The active pane/session changed while the request was in flight; the
    // queued update will render the new repository, so drop this stale result.
    if (workDir !== getActiveWorkDir()) {
        if (!gitStatusQueued) updateGitStatus();
        return;
    }

    setGitPanelLoading(false);

    if (failed) {
        // Never leave the previous repo's data behind when the new repo
        // cannot be inspected.
        if (gitRenderedWorkDir !== workDir) {
            resetGitView();
            renderGitEmpty('Failed to load git status.');
        }
        return;
    }

    if (!res || !res.isGitRepo) {
        updateGitButtonBadge(0);
        if (gitRenderedWorkDir !== workDir) resetGitView();
        if (!dom.gitPanelEl.classList.contains('hidden')) {
            renderGitEmpty('No git repository detected in active pane.');
        }
        return;
    }

    const changes = res.changes || [];
    const changeCount = changes.length;
    updateGitButtonBadge(changeCount);

    if (dom.gitPanelEl.classList.contains('hidden')) {
        gitRenderedWorkDir = workDir;
        return;
    }

    // Prefix the signature with the work dir so switching to another repo that
    // happens to have an identical status still re-renders the panel.
    const signature = workDir + '|' + (res.branch || '') + '|' + (res.headHash || '') + '|' + changes
        .map(ch => `${ch.path}:${ch.status}:${ch.staged ? 1 : 0}:${ch.unstaged ? 1 : 0}`)
        .join(',');
    if (signature === lastGitSignature && gitRenderedWorkDir === workDir) {
        // Nothing changed since the last render: avoid rebuilding the DOM
        // every poll tick.
        return;
    }
    lastGitSignature = signature;
    gitStatusForce = false;
    gitRenderedWorkDir = workDir;

    dom.gitBranchBadgeEl.textContent = res.branch || 'main';
    dom.gitBranchBadgeEl.title = res.root || '';

    const stagedCount = changes.filter(ch => ch.staged).length;
    if (dom.gitStagedCountEl) dom.gitStagedCountEl.textContent = `${stagedCount} staged`;
    if (dom.gitChangesCountEl) dom.gitChangesCountEl.textContent = `${changeCount}`;

    renderGitChanges(workDir, changes);

    // Refresh the diff preview for the currently selected file, if it still
    // shows up in the status.
    if (selectedDiffPath) {
        const stillThere = changes.some(ch => ch.path === selectedDiffPath);
        if (stillThere) {
            showDiff(workDir, selectedDiffPath);
        } else {
            closeDiffView();
        }
    }

    renderGitBranches(workDir, res.branch);
    // The status already knows HEAD; skip re-reading the log when nothing new
    // was committed.
    refreshGitLog(workDir, res.headHash || '');
}

function renderGitEmpty(msg) {
    dom.gitBranchBadgeEl.textContent = 'Not a git repo';
    dom.gitChangesContainerEl.innerHTML = `<div class="git-empty">${msg}</div>`;
    if (dom.gitLogContainerEl) dom.gitLogContainerEl.innerHTML = '';
    if (dom.gitStagedCountEl) dom.gitStagedCountEl.textContent = '';
    if (dom.gitChangesCountEl) dom.gitChangesCountEl.textContent = '';
    if (dom.gitBranchSelectEl) dom.gitBranchSelectEl.innerHTML = '';
    if (dom.gitOpOutputEl) {
        dom.gitOpOutputEl.textContent = '';
        dom.gitOpOutputEl.classList.add('hidden');
    }
    lastGitSignature = '';
    lastBranchListKey = '';
    branchRequestSeq++;
    clearGitLogState();
}

// --- Git API calls (Wails bindings with HTTP API fallback) ---

async function callGitStatus(workDir) {
    if (isWails()) return await window.go.main.App.GetGitStatus(workDir);
    return await apiGet(`/api/git/status?dir=${encodeURIComponent(workDir)}`);
}

async function callGitPush(workDir) {
    if (isWails()) return await window.go.main.App.GitPush(workDir);
    return await apiPost('/api/git/push', { workDir });
}

async function callGitPull(workDir) {
    if (isWails()) return await window.go.main.App.GitPull(workDir);
    return await apiPost('/api/git/pull', { workDir });
}

async function callGitFetch(workDir) {
    if (isWails()) return await window.go.main.App.GitFetch(workDir);
    return await apiPost('/api/git/fetch', { workDir });
}

async function callGitCommit(workDir, message) {
    if (isWails()) return await window.go.main.App.GitCommit(workDir, message);
    return await apiPost('/api/git/commit', { workDir, message });
}

async function callGitStageAll(workDir) {
    if (isWails()) return await window.go.main.App.GitStageAll(workDir);
    return await apiPost('/api/git/stage-all', { workDir });
}

async function callGitStagePaths(workDir, paths) {
    if (isWails()) return await window.go.main.App.GitStage(workDir, paths);
    return await apiPost('/api/git/stage', { workDir, paths });
}

async function callGitUnstagePaths(workDir, paths) {
    if (isWails()) return await window.go.main.App.GitUnstage(workDir, paths);
    return await apiPost('/api/git/unstage', { workDir, paths });
}

async function callGitCheckout(workDir, branch) {
    if (isWails()) return await window.go.main.App.GitCheckout(workDir, branch);
    return await apiPost('/api/git/checkout', { workDir, branch });
}

async function callGitLog(workDir, limit, before) {
    if (isWails()) return await window.go.main.App.GetGitLog(workDir, limit, before || '');
    let path = `/api/git/log?dir=${encodeURIComponent(workDir)}&limit=${limit}`;
    if (before) path += `&before=${encodeURIComponent(before)}`;
    return await apiGet(path);
}

async function callGitBranches(workDir) {
    if (isWails()) return await window.go.main.App.GetGitBranches(workDir);
    return await apiGet(`/api/git/branches?dir=${encodeURIComponent(workDir)}`);
}

async function callGitDiff(workDir, path) {
    if (isWails()) return await window.go.main.App.GetGitDiff(workDir, path);
    return await apiGet(`/api/git/diff?dir=${encodeURIComponent(workDir)}&path=${encodeURIComponent(path)}`);
}

async function callGitShow(workDir, hash) {
    if (isWails()) return await window.go.main.App.GetGitCommitDetail(workDir, hash);
    return await apiGet(`/api/git/show?dir=${encodeURIComponent(workDir)}&hash=${encodeURIComponent(hash)}`);
}

async function callLoadGitFlags(workDir) {
    const res = await apiPost('/api/git/flags/load', { workDir });
    return Array.isArray(res) ? res : [];
}

async function callSaveGitFlags(workDir, hashes) {
    const res = await apiPost('/api/git/flags/save', { workDir, hashes });
    if (!res || res.success !== true) {
        throw new Error('Failed to save git flags');
    }
}

async function copyTextToClipboard(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
        try {
            await navigator.clipboard.writeText(text);
            return true;
        } catch (e) {
            // Fall through to execCommand fallback below.
        }
    }
    try {
        const ta = document.createElement('textarea');
        ta.value = text;
        ta.setAttribute('readonly', '');
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        ta.style.pointerEvents = 'none';
        document.body.appendChild(ta);
        ta.select();
        const ok = document.execCommand('copy');
        document.body.removeChild(ta);
        return ok;
    } catch (e) {
        return false;
    }
}

function applyFlagStateToItem(itemEl, flagged) {
    if (!itemEl) return;
    itemEl.classList.toggle('is-flagged', flagged);
    const btn = itemEl.querySelector('.git-log-flag-btn');
    if (btn) {
        btn.classList.toggle('is-flagged', flagged);
        btn.title = flagged ? 'Remove flag' : 'Flag commit';
        btn.setAttribute('aria-pressed', flagged ? 'true' : 'false');
        btn.setAttribute('aria-label', btn.title);
    }
}

function syncGitLogFlagUI() {
    if (!dom.gitLogContainerEl) return;
    dom.gitLogContainerEl.querySelectorAll('.git-log-item').forEach(el => {
        const hash = el.dataset.hash;
        if (hash) applyFlagStateToItem(el, gitLogFlags.has(hash));
    });
}

async function ensureGitFlagsLoaded(workDir) {
    if (!workDir) return false;
    if (gitLogFlagsWorkDir === workDir) return true;
    const seq = ++gitLogFlagsSeq;
    try {
        const hashes = await callLoadGitFlags(workDir);
        if (seq !== gitLogFlagsSeq) return false;
        gitLogFlags = new Set(hashes);
        gitLogFlagsWorkDir = workDir;
        syncGitLogFlagUI();
        return true;
    } catch (e) {
        if (seq !== gitLogFlagsSeq) return false;
        console.error('Failed to load git flags:', e);
        return false;
    }
}

async function resyncGitFlags(workDir) {
    if (!workDir || gitLogFlagsWorkDir !== workDir) return;
    const seq = ++gitLogFlagsSeq;
    try {
        const hashes = await callLoadGitFlags(workDir);
        if (seq !== gitLogFlagsSeq || gitLogFlagsWorkDir !== workDir) return;
        gitLogFlags = new Set(hashes);
        syncGitLogFlagUI();
    } catch (e) {
        console.error('Failed to resync git flags:', e);
    }
}

async function toggleGitCommitFlag(workDir, hash) {
    if (!workDir || !hash) return;
    if (gitLogFlagsWorkDir !== workDir) {
        const loaded = await ensureGitFlagsLoaded(workDir);
        if (!loaded) {
            showToast('Failed to load commit flags', 'error');
            return;
        }
    }
    const nextFlagged = !gitLogFlags.has(hash);
    if (nextFlagged) {
        gitLogFlags.add(hash);
    } else {
        gitLogFlags.delete(hash);
    }
    syncGitLogFlagUI();

    gitFlagSaveChain = gitFlagSaveChain
        .then(() => {
            if (gitLogFlagsWorkDir !== workDir) return;
            return callSaveGitFlags(workDir, Array.from(gitLogFlags));
        })
        .catch(async (e) => {
            console.error('Failed to save git flags:', e);
            showToast('Failed to save commit flag', 'error');
            await resyncGitFlags(workDir);
        });
}

// --- Git actions ---

async function gitRemoteAction(action) {
    const workDir = getActiveWorkDir();
    if (!workDir) return;
    const name = { fetch: 'Fetch', pull: 'Pull', push: 'Push' }[action];
    if (!name) return;
    let res;
    try {
        if (action === 'fetch') res = await callGitFetch(workDir);
        else if (action === 'pull') res = await callGitPull(workDir);
        else res = await callGitPush(workDir);
    } catch (e) {
        showOpOutput({ success: false, error: `${name} failed: ${e}` });
        return;
    }
    showOpOutput(res);
    await updateGitStatus();
}

async function gitCommitAction() {
    const workDir = getActiveWorkDir();
    if (!workDir) return;
    const inputEl = document.getElementById('git-commit-message');
    const message = inputEl ? inputEl.value.trim() : '';
    if (!message) {
        showToast('Enter a commit message first', 'warning');
        if (inputEl) inputEl.focus();
        return;
    }
    try {
        const res = await callGitCommit(workDir, message);
        showOpOutput(res);
        if (res && res.success && inputEl) inputEl.value = '';
        await updateGitStatus();
    } catch (e) {
        showOpOutput({ success: false, error: `Commit failed: ${e.message || e}` });
    }
}

async function gitStageAllAction() {
    const workDir = getActiveWorkDir();
    if (!workDir) return;
    try {
        const res = await callGitStageAll(workDir);
        showOpOutput(res);
        await updateGitStatus();
    } catch (e) {
        showOpOutput({ success: false, error: `Stage failed: ${e.message || e}` });
    }
}

async function gitStagePath(workDir, path, staged) {
    try {
        const res = staged
            ? await callGitUnstagePaths(workDir, [path])
            : await callGitStagePaths(workDir, [path]);
        showOpOutput(res);
        await updateGitStatus();
    } catch (e) {
        showOpOutput({ success: false, error: `${staged ? 'Unstage' : 'Stage'} failed: ${e.message || e}` });
    }
}

// --- Rendering ---

function renderGitChanges(workDir, changes) {
    dom.gitChangesContainerEl.innerHTML = '';

    if (!changes || changes.length === 0) {
        dom.gitChangesContainerEl.innerHTML = '<div class="git-empty">Working tree clean</div>';
        return;
    }

    // Group changes by directory (excluding filename)
    const groups = {};
    changes.forEach(ch => {
        const lastSlash = ch.path.lastIndexOf('/');
        let dir = '.';
        let filename = ch.path;
        if (lastSlash !== -1) {
            dir = ch.path.substring(0, lastSlash);
            filename = ch.path.substring(lastSlash + 1);
        }
        if (!groups[dir]) {
            groups[dir] = [];
        }
        groups[dir].push(ch);
    });

    Object.keys(groups).sort().forEach(dir => {
        const groupEl = document.createElement('div');
        groupEl.className = 'git-group';

        const header = document.createElement('div');
        header.className = 'git-group-header';
        const headerLabel = document.createElement('span');
        headerLabel.textContent = '📂 ';
        const dirEl = document.createElement('span');
        dirEl.className = 'git-group-dir';
        dirEl.textContent = dir;
        header.appendChild(headerLabel);
        header.appendChild(dirEl);
        groupEl.appendChild(header);

        const itemsBox = document.createElement('div');
        itemsBox.className = 'git-group-items';

        groups[dir].forEach(ch => {
            const itemEl = document.createElement('div');
            itemEl.className = 'git-file-item' + (ch.staged ? ' staged' : '');
            itemEl.title = ch.path;

            const tag = document.createElement('span');
            tag.className = `status-tag ${ch.status}`;
            tag.textContent = ch.status;
            itemEl.appendChild(tag);

            const nameEl = document.createElement('span');
            nameEl.className = 'git-file-name';
            const lastSlash = ch.path.lastIndexOf('/');
            nameEl.textContent = lastSlash !== -1 ? ch.path.substring(lastSlash + 1) : ch.path;
            nameEl.title = `View diff: ${ch.path}`;
            nameEl.addEventListener('click', () => showDiff(workDir, ch.path));
            itemEl.appendChild(nameEl);

            const diffBtn = document.createElement('button');
            diffBtn.className = 'git-file-btn';
            diffBtn.textContent = '⤢';
            diffBtn.title = 'View diff';
            diffBtn.addEventListener('click', () => showDiff(workDir, ch.path));
            itemEl.appendChild(diffBtn);

            const stageBtn = document.createElement('button');
            stageBtn.className = 'git-file-btn' + (ch.staged ? ' stage-on' : '');
            stageBtn.textContent = ch.staged ? '−' : '＋';
            stageBtn.title = ch.staged ? 'Unstage' : 'Stage';
            stageBtn.addEventListener('click', () => gitStagePath(workDir, ch.path, ch.staged));
            itemEl.appendChild(stageBtn);

            itemsBox.appendChild(itemEl);
        });

        groupEl.appendChild(itemsBox);
        dom.gitChangesContainerEl.appendChild(groupEl);
    });
}

async function renderGitBranches(workDir, currentBranch) {
    if (!dom.gitBranchSelectEl) return;
    // Don't clobber the dropdown while the user is interacting with it.
    if (document.activeElement === dom.gitBranchSelectEl) return;

    // The branch list only changes when the checked-out branch changes or the
    // user refreshes; avoid re-reading it on every status poll.
    const key = `${workDir}|${currentBranch || ''}`;
    if (key === lastBranchListKey && dom.gitBranchSelectEl.options.length > 0) return;

    const seq = ++branchRequestSeq;
    let branches = [];
    try {
        branches = await callGitBranches(workDir);
    } catch (e) {
        return;
    }
    // Drop stale results (repo switched or view reset while in flight).
    if (seq !== branchRequestSeq) return;
    if (workDir !== getActiveWorkDir()) return;
    if (!Array.isArray(branches)) return;
    lastBranchListKey = key;

    const selected = currentBranch || dom.gitBranchSelectEl.value;
    dom.gitBranchSelectEl.innerHTML = '';
    branches.forEach(b => {
        const opt = document.createElement('option');
        opt.value = b.name;
        opt.textContent = b.name + (b.current ? ' *' : '');
        if (b.name === selected) opt.selected = true;
        dom.gitBranchSelectEl.appendChild(opt);
    });
    if (branches.length === 0) {
        const opt = document.createElement('option');
        opt.value = '';
        opt.textContent = '(no branches)';
        dom.gitBranchSelectEl.appendChild(opt);
    }
}

// Commit dates come from the backend as local time "YYYY-MM-DD HH:MM".
function isTodayCommit(dateStr) {
    if (!dateStr) return false;
    const now = new Date();
    const y = now.getFullYear();
    const m = String(now.getMonth() + 1).padStart(2, '0');
    const d = String(now.getDate()).padStart(2, '0');
    return dateStr.startsWith(`${y}-${m}-${d}`);
}

function createGitLogItem(workDir, c) {
    const itemEl = document.createElement('div');
    const isToday = isTodayCommit(c.date);
    const isFlagged = gitLogFlags.has(c.hash);
    itemEl.className = 'git-log-item'
        + (c.isHead ? ' is-head' : '')
        + (isToday ? ' is-today' : '')
        + (isFlagged ? ' is-flagged' : '');
    itemEl.dataset.hash = c.hash;

    const top = document.createElement('div');
    top.className = 'git-log-top';

    const hashEl = document.createElement('span');
    hashEl.className = 'git-log-hash';
    hashEl.textContent = c.shortHash;
    hashEl.title = `View commit detail: ${c.hash}`;
    hashEl.addEventListener('click', () => showCommitDetail(workDir, c.hash));
    top.appendChild(hashEl);

    if (c.refs && c.refs.length > 0) {
        const refsEl = document.createElement('span');
        refsEl.className = 'git-log-refs';
        refsEl.textContent = c.refs.join(', ');
        top.appendChild(refsEl);
    }

    const actionsEl = document.createElement('div');
    actionsEl.className = 'git-log-actions';

    const copyBtn = document.createElement('button');
    copyBtn.type = 'button';
    copyBtn.className = 'git-log-action-btn git-log-copy-btn';
    copyBtn.innerHTML = COPY_ICON_SVG;
    copyBtn.title = `Copy commit hash (${c.shortHash})`;
    copyBtn.setAttribute('aria-label', `Copy commit hash ${c.shortHash}`);
    let copyResetTimer = null;
    copyBtn.addEventListener('click', async (e) => {
        e.stopPropagation();
        const ok = await copyTextToClipboard(c.shortHash);
        if (!ok) {
            showToast('Failed to copy commit hash', 'error');
            return;
        }
        showToast(`Copied ${c.shortHash}`, 'success');
        copyBtn.classList.add('is-copied');
        copyBtn.innerHTML = CHECK_ICON_SVG;
        if (copyResetTimer) clearTimeout(copyResetTimer);
        copyResetTimer = setTimeout(() => {
            copyBtn.classList.remove('is-copied');
            copyBtn.innerHTML = COPY_ICON_SVG;
            copyResetTimer = null;
        }, 1200);
    });
    actionsEl.appendChild(copyBtn);

    const flagBtn = document.createElement('button');
    flagBtn.type = 'button';
    flagBtn.className = 'git-log-action-btn git-log-flag-btn' + (isFlagged ? ' is-flagged' : '');
    flagBtn.innerHTML = FLAG_ICON_SVG;
    flagBtn.title = isFlagged ? 'Remove flag' : 'Flag commit';
    flagBtn.setAttribute('aria-pressed', isFlagged ? 'true' : 'false');
    flagBtn.setAttribute('aria-label', flagBtn.title);
    flagBtn.addEventListener('click', (e) => {
        e.stopPropagation();
        toggleGitCommitFlag(workDir, c.hash);
    });
    actionsEl.appendChild(flagBtn);

    top.appendChild(actionsEl);
    itemEl.appendChild(top);

    const msgEl = document.createElement('div');
    msgEl.className = 'git-log-msg';
    msgEl.textContent = c.subject;
    itemEl.appendChild(msgEl);

    const metaEl = document.createElement('div');
    metaEl.className = 'git-log-meta';

    const authorEl = document.createElement('span');
    authorEl.className = 'git-log-author';
    authorEl.textContent = c.author;
    metaEl.appendChild(authorEl);

    const sepEl = document.createElement('span');
    sepEl.className = 'git-log-meta-sep';
    sepEl.textContent = ' · ';
    metaEl.appendChild(sepEl);

    const dateEl = document.createElement('span');
    dateEl.className = 'git-log-date';
    dateEl.textContent = c.date;
    metaEl.appendChild(dateEl);

    if (isToday) {
        const todayEl = document.createElement('span');
        todayEl.className = 'git-log-today-badge';
        todayEl.textContent = 'TODAY';
        metaEl.appendChild(todayEl);
    }
    itemEl.appendChild(metaEl);

    return itemEl;
}

function appendGitLogItems(workDir, commits) {
    const frag = document.createDocumentFragment();
    commits.forEach(c => frag.appendChild(createGitLogItem(workDir, c)));
    const footer = dom.gitLogContainerEl.querySelector('.git-log-footer');
    if (footer) dom.gitLogContainerEl.insertBefore(frag, footer);
    else dom.gitLogContainerEl.appendChild(frag);
}

function ensureGitLogObserver() {
    if (typeof IntersectionObserver === 'undefined' || !dom.gitLogContainerEl) return;
    const footer = dom.gitLogContainerEl.querySelector('.git-log-footer');
    if (!footer) return;
    if (!gitLogState.observer) {
        gitLogState.observer = new IntersectionObserver((entries) => {
            if (!gitLogState.hasMore || gitLogState.loading || gitLogState.error) return;
            if (entries.some(e => e.isIntersecting)) loadMoreGitLog();
        }, { root: dom.gitLogContainerEl, rootMargin: '80px' });
    }
    gitLogState.observer.disconnect();
    gitLogState.observer.observe(footer);
}

function renderGitLogFooter() {
    if (!dom.gitLogContainerEl) return;
    let footer = dom.gitLogContainerEl.querySelector('.git-log-footer');
    if (!footer) {
        footer = document.createElement('div');
        footer.className = 'git-log-footer';
        dom.gitLogContainerEl.appendChild(footer);
    }
    footer.textContent = '';
    if (gitLogState.loading) {
        const status = document.createElement('span');
        status.className = 'git-log-footer-status';
        status.textContent = 'Loading…';
        footer.appendChild(status);
        return;
    }
    if (gitLogState.error) {
        const retry = document.createElement('button');
        retry.type = 'button';
        retry.className = 'git-log-footer-btn';
        retry.textContent = 'Failed to load. Retry';
        retry.addEventListener('click', retryGitLog);
        footer.appendChild(retry);
        return;
    }
    if (gitLogState.hasMore) {
        const more = document.createElement('button');
        more.type = 'button';
        more.className = 'git-log-footer-btn';
        more.textContent = 'Load more';
        more.addEventListener('click', () => loadMoreGitLog());
        footer.appendChild(more);
    } else if (gitLogState.commits.length > 0) {
        const status = document.createElement('span');
        status.className = 'git-log-footer-status';
        status.textContent = 'End of history';
        footer.appendChild(status);
    }
    ensureGitLogObserver();
}

function renderGitLogItems(workDir) {
    if (!dom.gitLogContainerEl) return;
    dom.gitLogContainerEl.innerHTML = '';
    if (gitLogState.commits.length === 0) {
        dom.gitLogContainerEl.innerHTML = '<div class="git-empty">No commits yet.</div>';
        return;
    }
    appendGitLogItems(workDir, gitLogState.commits);
    renderGitLogFooter();
}

function applyGitLogPage(workDir, page) {
    gitLogState.workDir = workDir;
    gitLogState.commits = Array.isArray(page.commits) ? page.commits : [];
    gitLogState.nextCursor = page.nextCursor || '';
    gitLogState.hasMore = !!page.hasMore;
    gitLogState.headHash = gitLogState.commits[0] ? gitLogState.commits[0].hash : '';
    gitLogState.error = false;
    renderGitLogItems(workDir);
}

function retryGitLog() {
    // Reload from the first page: a failed "load more" is usually caused by a
    // rewritten history (stale cursor), which only a reset can recover from.
    resetGitLog(gitLogState.workDir);
}

async function resetGitLog(workDir) {
    if (!workDir || !dom.gitLogContainerEl) return;
    const seq = ++gitLogRequestSeq;
    gitLogState.workDir = workDir;
    gitLogState.loading = true;
    gitLogState.error = false;
    renderGitLogFooter();
    try {
        const [page] = await Promise.all([
            callGitLog(workDir, GIT_LOG_PAGE_SIZE, ''),
            ensureGitFlagsLoaded(workDir),
        ]);
        if (seq !== gitLogRequestSeq) return;
        gitLogState.loading = false;
        applyGitLogPage(workDir, page);
    } catch (e) {
        if (seq !== gitLogRequestSeq) return;
        gitLogState.loading = false;
        gitLogState.error = true;
        renderGitLogFooter();
    }
}

async function loadMoreGitLog() {
    if (gitLogState.loading || !gitLogState.hasMore || !gitLogState.nextCursor || !gitLogState.workDir) return;
    const workDir = gitLogState.workDir;
    const cursor = gitLogState.nextCursor;
    const seq = ++gitLogRequestSeq;
    gitLogState.loading = true;
    gitLogState.error = false;
    renderGitLogFooter();
    try {
        const page = await callGitLog(workDir, GIT_LOG_PAGE_SIZE, cursor);
        if (seq !== gitLogRequestSeq) return;
        gitLogState.loading = false;
        const commits = Array.isArray(page.commits) ? page.commits : [];
        gitLogState.commits = gitLogState.commits.concat(commits);
        gitLogState.nextCursor = page.nextCursor || '';
        gitLogState.hasMore = !!page.hasMore;
        appendGitLogItems(workDir, commits);
        renderGitLogFooter();
    } catch (e) {
        if (seq !== gitLogRequestSeq) return;
        gitLogState.loading = false;
        gitLogState.error = true;
        renderGitLogFooter();
    }
}

async function refreshGitLog(workDir, headHash = '') {
    if (!dom.gitLogContainerEl) return;
    if (gitLogForceReload) {
        gitLogForceReload = false;
        resetGitLog(workDir);
        return;
    }
    if (gitLogState.workDir !== workDir) {
        resetGitLog(workDir);
        return;
    }
    if (gitLogState.loading) return;
    // HEAD is unchanged, so the first page cannot have new commits. This
    // avoids fetching/traversing the log on every poll tick.
    if (headHash && gitLogState.headHash === headHash) return;

    const seq = ++gitLogRequestSeq;
    let page;
    try {
        page = await callGitLog(workDir, GIT_LOG_PAGE_SIZE, '');
    } catch (e) {
        return;
    }
    if (seq !== gitLogRequestSeq) return;
    const pageHead = page && Array.isArray(page.commits) && page.commits[0] ? page.commits[0].hash : '';
    if (pageHead === gitLogState.headHash) return;
    applyGitLogPage(workDir, page);
}

function renderGitDiff(container, text) {
    container.textContent = '';
    if (!text) return;
    const lines = text.split('\n');

    let oldLine = 0;
    let newLine = 0;
    let inHunk = false;
    const entries = lines.map((line) => {
        const entry = { line, cls: '', oldNum: null, newNum: null };
        const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
        if (hunk) {
            oldLine = parseInt(hunk[1], 10);
            newLine = parseInt(hunk[2], 10);
            inHunk = true;
            entry.cls = 'git-diff-hunk';
        } else if (/^(diff |index |similarity |new file mode |deleted file mode |old mode |new mode |rename |copy |Binary files |\\)/.test(line)) {
            inHunk = false;
            entry.cls = 'git-diff-meta';
        } else if (!inHunk && (/^--- /.test(line) || /^\+\+\+ /.test(line))) {
            entry.cls = 'git-diff-meta';
        } else if (/^\+/.test(line)) {
            entry.cls = 'git-diff-add';
            entry.newNum = newLine++;
        } else if (/^-/.test(line)) {
            entry.cls = 'git-diff-del';
            entry.oldNum = oldLine++;
        } else if (/^=== /.test(line)) {
            entry.cls = 'git-diff-sep';
        } else if (/^ /.test(line) && (oldLine > 0 || newLine > 0)) {
            entry.oldNum = oldLine++;
            entry.newNum = newLine++;
        }
        return entry;
    });

    let oldWidth = 0;
    let newWidth = 0;
    for (const entry of entries) {
        if (entry.oldNum !== null) oldWidth = Math.max(oldWidth, String(entry.oldNum).length);
        if (entry.newNum !== null) newWidth = Math.max(newWidth, String(entry.newNum).length);
    }

    const frag = document.createDocumentFragment();
    for (const entry of entries) {
        const span = document.createElement('span');
        span.textContent = entry.line;
        span.className = 'git-diff-line';
        if (entry.cls) span.classList.add(entry.cls);
        if (entry.oldNum !== null || entry.newNum !== null) {
            const oldPart = entry.oldNum !== null ? String(entry.oldNum).padStart(oldWidth) : ' '.repeat(oldWidth);
            const newPart = entry.newNum !== null ? String(entry.newNum).padStart(newWidth) : ' '.repeat(newWidth);
            span.dataset.gutter = `${oldPart} ${newPart}`;
        }
        frag.appendChild(span);
    }
    container.appendChild(frag);
}

let diffMinimapRegions = [];

// Minimap wiring: both the working-tree diff viewer and the per-file commit
// viewer show the same change overview band so hunks can be jumped to directly.
function getDiffMinimapParts(target) {
    if (target === 'commit') {
        return {
            container: dom.gitCommitContentEl,
            minimap: dom.gitCommitMinimapEl,
            viewport: dom.gitCommitMinimapViewportEl,
        };
    }
    return {
        container: dom.gitDiffContentEl,
        minimap: dom.gitDiffMinimapEl,
        viewport: dom.gitDiffMinimapViewportEl,
    };
}

// Preserve per-line newlines when copying a selection from the diff / commit
// viewers (lines are rendered as block spans without literal \n characters).
function handleGitDiffCopy(e) {
    const sel = window.getSelection();
    if (!sel || sel.rangeCount === 0 || sel.isCollapsed) return;
    const range = sel.getRangeAt(0);
    const container = e.currentTarget;
    if (!container || !container.contains(range.commonAncestorContainer)) return;

    const parts = [];
    container.querySelectorAll('.git-diff-line').forEach(line => {
        if (!range.intersectsNode(line)) return;
        const lineRange = document.createRange();
        lineRange.selectNodeContents(line);
        const clipped = range.cloneRange();
        if (clipped.compareBoundaryPoints(Range.START_TO_START, lineRange) < 0) {
            clipped.setStart(lineRange.startContainer, lineRange.startOffset);
        }
        if (clipped.compareBoundaryPoints(Range.END_TO_END, lineRange) > 0) {
            clipped.setEnd(lineRange.endContainer, lineRange.endOffset);
        }
        parts.push(clipped.toString());
    });
    if (parts.length === 0) return;

    e.clipboardData.setData('text/plain', parts.join('\n'));
    e.preventDefault();
    showToast('Copied to clipboard', 'info');
}

function clearDiffMinimap(target = 'diff') {
    if (target === 'diff') diffMinimapRegions = [];
    const { minimap, viewport } = getDiffMinimapParts(target);
    if (!minimap) return;
    minimap.querySelectorAll('.git-diff-minimap-seg').forEach(s => s.remove());
    if (viewport) {
        viewport.style.top = '0px';
        viewport.style.height = '0px';
    }
}

function collectDiffRegions(container) {
    const regions = [];
    let current = null;
    container.querySelectorAll('.git-diff-line').forEach(line => {
        const isChange = line.classList.contains('git-diff-add') || line.classList.contains('git-diff-del');
        if (isChange) {
            if (!current) current = { els: [] };
            current.els.push(line);
        } else if (current) {
            regions.push(current);
            current = null;
        }
    });
    if (current) regions.push(current);
    return regions;
}

function updateDiffMinimapViewport(target = 'diff') {
    const { container, minimap, viewport } = getDiffMinimapParts(target);
    if (!minimap || !viewport || !container) return;
    const scrollHeight = container.scrollHeight;
    const clientHeight = container.clientHeight;
    const minimapHeight = minimap.clientHeight;
    if (!scrollHeight || !minimapHeight || clientHeight >= scrollHeight) {
        viewport.style.top = '0px';
        viewport.style.height = '0px';
        return;
    }
    const vh = Math.max(10, clientHeight / scrollHeight * minimapHeight);
    const vtop = container.scrollTop / scrollHeight * minimapHeight;
    viewport.style.top = `${vtop}px`;
    viewport.style.height = `${vh}px`;
}

function buildDiffMinimap(container, target = 'diff') {
    clearDiffMinimap(target);
    const { minimap, viewport } = getDiffMinimapParts(target);
    if (!minimap || !viewport || !container) return;
    const scrollHeight = container.scrollHeight;
    const clientHeight = container.clientHeight;
    const minimapHeight = minimap.clientHeight;
    if (!scrollHeight || !minimapHeight || clientHeight >= scrollHeight) return;

    const regions = collectDiffRegions(container);
    if (target === 'diff') diffMinimapRegions = regions;
    const scale = minimapHeight / scrollHeight;
    regions.forEach((region, idx) => {
        const first = region.els[0];
        const last = region.els[region.els.length - 1];
        const top = first.offsetTop * scale;
        const bottom = (last.offsetTop + last.offsetHeight) * scale;
        const seg = document.createElement('div');
        seg.className = 'git-diff-minimap-seg';
        const hasAdd = region.els.some(el => el.classList.contains('git-diff-add'));
        const hasDel = region.els.some(el => el.classList.contains('git-diff-del'));
        seg.classList.add(hasAdd && hasDel ? 'is-mixed' : (hasAdd ? 'is-add' : 'is-del'));
        seg.style.top = `${top}px`;
        seg.style.height = `${Math.max(2, bottom - top)}px`;
        seg.title = `Hunk ${idx + 1}/${regions.length} · ${region.els.length} changed line${region.els.length > 1 ? 's' : ''}`;
        seg.addEventListener('click', (e) => {
            e.stopPropagation();
            container.scrollTop = Math.max(0, first.offsetTop - 8);
            updateDiffMinimapViewport(target);
        });
        seg.addEventListener('mouseenter', () => {
            seg.classList.add('is-hover');
            region.els.forEach(el => el.classList.add('git-diff-hover'));
        });
        seg.addEventListener('mouseleave', () => {
            seg.classList.remove('is-hover');
            region.els.forEach(el => el.classList.remove('git-diff-hover'));
        });
        minimap.insertBefore(seg, viewport);
    });
    updateDiffMinimapViewport(target);
}

// Scrolls the viewer to a specific hunk (1-based index) and briefly highlights
// its changed lines so the user can tell exactly where the jump landed.
function jumpToDiffHunk(container, target, index) {
    if (!container) return;
    const regions = collectDiffRegions(container);
    if (regions.length === 0) return;
    const clamped = Math.min(Math.max(index, 1), regions.length);
    const region = regions[clamped - 1];
    const first = region.els[0];
    container.scrollTop = Math.max(0, first.offsetTop - 8);
    region.els.forEach(el => el.classList.add('git-diff-flash'));
    setTimeout(() => region.els.forEach(el => el.classList.remove('git-diff-flash')), 900);
    updateDiffMinimapViewport(target);
}

function scrollDiffToFirstChange(container) {
    const first = container.querySelector('.git-diff-line.git-diff-add, .git-diff-line.git-diff-del');
    if (first) container.scrollTop = Math.max(0, first.offsetTop - 8);
}

async function showDiff(workDir, path) {
    if (!dom.gitDiffViewEl || !dom.gitDiffContentEl || !dom.gitDiffPathEl) return;
    const seq = ++diffRequestSeq;
    const wasHidden = dom.gitDiffViewEl.classList.contains('hidden');
    selectedDiffPath = path;
    let res;
    try {
        res = await callGitDiff(workDir, path);
    } catch (e) {
        if (seq !== diffRequestSeq) return;
        dom.gitDiffPathEl.textContent = path;
        dom.gitDiffContentEl.textContent = `Error: ${e.message || e}`;
        clearDiffMinimap();
        dom.gitDiffViewEl.classList.remove('hidden');
        return;
    }
    if (seq !== diffRequestSeq) return;
    if (res.error) {
        dom.gitDiffPathEl.textContent = path;
        dom.gitDiffContentEl.textContent = `Error: ${res.error}`;
        clearDiffMinimap();
    } else if (res.binary) {
        dom.gitDiffPathEl.textContent = path;
        dom.gitDiffContentEl.textContent = '(binary file — diff not available)';
        clearDiffMinimap();
    } else if (!res.staged && !res.unstaged) {
        dom.gitDiffPathEl.textContent = path;
        dom.gitDiffContentEl.textContent = '(no textual diff — new/untracked file)';
        clearDiffMinimap();
    } else {
        dom.gitDiffPathEl.textContent = path;
        const parts = [];
        if (res.staged) {
            parts.push('=== Staged ===\n' + res.staged);
        }
        if (res.unstaged) {
            parts.push('=== Unstaged ===\n' + res.unstaged);
        }
        renderGitDiff(dom.gitDiffContentEl, parts.join('\n'));
        dom.gitDiffViewEl.classList.remove('hidden');
        buildDiffMinimap(dom.gitDiffContentEl);
        if (wasHidden) scrollDiffToFirstChange(dom.gitDiffContentEl);
    }
    dom.gitDiffViewEl.classList.remove('hidden');
    updateDiffMinimapViewport();
}

// Guards against a slow commit response overwriting a newer selection / close.
let commitRequestSeq = 0;
let commitDetail = null;
let commitSelectedPath = null;

function setCommitLoading(visible, text = 'Loading commit changes…') {
    if (!dom.gitCommitLoadingEl) return;
    if (dom.gitCommitLoadingTextEl) dom.gitCommitLoadingTextEl.textContent = text;
    dom.gitCommitLoadingEl.classList.toggle('hidden', !visible);
}

function commitStatusClass(status) {
    switch (status) {
        case 'A': return 'is-added';
        case 'D': return 'is-deleted';
        case 'R': return 'is-renamed';
        default: return 'is-modified';
    }
}

function renderCommitFileList(files) {
    if (!dom.gitCommitFilesEl) return;
    dom.gitCommitFilesEl.innerHTML = '';
    files.forEach((file, idx) => {
        const itemEl = document.createElement('button');
        itemEl.type = 'button';
        itemEl.className = 'git-commit-file' + (file.path === commitSelectedPath ? ' active' : '');
        itemEl.dataset.path = file.path;
        itemEl.title = file.oldPath ? `${file.oldPath} → ${file.path}` : file.path;

        const tag = document.createElement('span');
        tag.className = `status-tag commit-file-status ${commitStatusClass(file.status)}`;
        tag.textContent = file.status || 'M';
        itemEl.appendChild(tag);

        const nameWrap = document.createElement('span');
        nameWrap.className = 'git-commit-file-name';
        const nameEl = document.createElement('span');
        nameEl.className = 'git-commit-file-base';
        const lastSlash = file.path.lastIndexOf('/');
        nameEl.textContent = lastSlash !== -1 ? file.path.substring(lastSlash + 1) : file.path;
        nameWrap.appendChild(nameEl);
        const dirEl = document.createElement('span');
        dirEl.className = 'git-commit-file-dir';
        dirEl.textContent = file.oldPath
            ? `${file.oldPath} → ${lastSlash !== -1 ? file.path.substring(0, lastSlash) : ''}`
            : (lastSlash !== -1 ? file.path.substring(0, lastSlash) : '');
        nameWrap.appendChild(dirEl);
        itemEl.appendChild(nameWrap);

        const statsEl = document.createElement('span');
        statsEl.className = 'git-commit-file-stats';
        if (file.binary) {
            statsEl.textContent = 'bin';
        } else {
            if (file.additions > 0) {
                const addEl = document.createElement('span');
                addEl.className = 'stat-add';
                addEl.textContent = `+${file.additions}`;
                statsEl.appendChild(addEl);
            }
            if (file.deletions > 0) {
                const delEl = document.createElement('span');
                delEl.className = 'stat-del';
                delEl.textContent = `-${file.deletions}`;
                statsEl.appendChild(delEl);
            }
            if (file.additions === 0 && file.deletions === 0) statsEl.textContent = '0';
        }
        itemEl.appendChild(statsEl);

        itemEl.addEventListener('click', () => selectCommitFile(file.path));
        dom.gitCommitFilesEl.appendChild(itemEl);
    });
}

function selectCommitFile(path) {
    if (!commitDetail || !dom.gitCommitContentEl) return;
    const file = (commitDetail.files || []).find(f => f.path === path);
    if (!file) return;
    commitSelectedPath = path;
    if (dom.gitCommitFilesEl) {
        dom.gitCommitFilesEl.querySelectorAll('.git-commit-file').forEach(el => {
            el.classList.toggle('active', el.dataset.path === path);
        });
    }
    if (dom.gitCommitContentEl.dataset.renderedFor === `${commitDetail.hash}:${path}`) {
        dom.gitCommitContentEl.scrollTop = 0;
        updateDiffMinimapViewport('commit');
        return;
    }
    let text = file.diff || '';
    if (file.binary && !text) text = 'Binary files differ\n';
    if (!text) text = '(no textual diff)\n';
    renderGitDiff(dom.gitCommitContentEl, text);
    dom.gitCommitContentEl.dataset.renderedFor = `${commitDetail.hash}:${path}`;
    dom.gitCommitContentEl.scrollTop = 0;
    buildDiffMinimap(dom.gitCommitContentEl, 'commit');
}

function renderCommitMeta(res) {
    if (!dom.gitCommitMetaEl) return;
    dom.gitCommitMetaEl.innerHTML = '';
    const metaItems = [
        ['Author', `${res.author} <${res.email}>`],
        ['Date', res.date || ''],
    ];
    metaItems.forEach(([label, value]) => {
        const el = document.createElement('span');
        el.className = 'git-commit-meta-item';
        if (label === 'Date' && isTodayCommit(value)) {
            el.classList.add('is-today');
        }
        const labelEl = document.createElement('span');
        labelEl.className = 'git-commit-meta-label';
        labelEl.textContent = label;
        el.appendChild(labelEl);
        el.appendChild(document.createTextNode(value));
        if (label === 'Date' && isTodayCommit(value)) {
            const todayEl = document.createElement('span');
            todayEl.className = 'git-log-today-badge';
            todayEl.textContent = 'TODAY';
            el.appendChild(todayEl);
        }
        dom.gitCommitMetaEl.appendChild(el);
    });
    if (res.parent) {
        const el = document.createElement('span');
        el.className = 'git-commit-meta-item';
        const labelEl = document.createElement('span');
        labelEl.className = 'git-commit-meta-label';
        labelEl.textContent = 'Parent';
        el.appendChild(labelEl);
        el.appendChild(document.createTextNode(res.parent.slice(0, 7)));
        dom.gitCommitMetaEl.appendChild(el);
    }
    const msgEl = document.createElement('pre');
    msgEl.className = 'git-commit-message';
    msgEl.textContent = res.message || '';
    dom.gitCommitMetaEl.appendChild(msgEl);
}

async function showCommitDetail(workDir, hash) {
    if (!dom.gitCommitViewEl || !dom.gitCommitContentEl || !dom.gitCommitPathEl) return;
    const seq = ++commitRequestSeq;
    selectedCommitHash = hash;
    selectedDiffPath = null;
    commitDetail = null;
    commitSelectedPath = null;

    dom.gitCommitPathEl.textContent = `commit ${hash.slice(0, 7)}`;
    if (dom.gitCommitMetaEl) dom.gitCommitMetaEl.innerHTML = '';
    if (dom.gitCommitFilesEl) dom.gitCommitFilesEl.innerHTML = '';
    dom.gitCommitContentEl.textContent = '';
    dom.gitCommitContentEl.dataset.renderedFor = '';
    // Show the modal immediately with a loading overlay: large commits can
    // take a while to read and diff on the backend.
    dom.gitCommitViewEl.classList.remove('hidden');
    setCommitLoading(true, 'Loading commit changes…');

    let res;
    try {
        res = await callGitShow(workDir, hash);
    } catch (e) {
        if (seq !== commitRequestSeq) return;
        setCommitLoading(false);
        dom.gitCommitContentEl.textContent = `Error: ${e.message || e}`;
        return;
    }
    if (seq !== commitRequestSeq) return;
    setCommitLoading(false);

    if (res.error) {
        dom.gitCommitPathEl.textContent = hash;
        dom.gitCommitContentEl.textContent = `Error: ${res.error}`;
        return;
    }

    dom.gitCommitPathEl.textContent = `commit ${res.shortHash || hash}`;
    renderCommitMeta(res);

    let files = Array.isArray(res.files) ? res.files : null;
    if (!files) {
        // Fallback for older backends that only return a combined diff string.
        const split = splitCombinedDiff(res.diff || '');
        files = split.length > 0 ? split : [{ path: '(all changes)', status: 'M', diff: res.diff || '' }];
    }
    commitDetail = { ...res, files };
    renderCommitFileList(files);

    if (files.length === 0) {
        dom.gitCommitContentEl.textContent = '(no diff)';
        return;
    }
    selectCommitFile(files[0].path);
}

// splitCombinedDiff splits a concatenated "diff --git a/... b/..." string into
// per-file entries (used only when the backend does not return `files`).
function splitCombinedDiff(diff) {
    if (!diff) return [];
    const out = [];
    const parts = diff.split(/^diff --git /m);
    parts.forEach(part => {
        if (!part.trim()) return;
        const firstLineEnd = part.indexOf('\n');
        const header = firstLineEnd === -1 ? part : part.slice(0, firstLineEnd);
        const body = firstLineEnd === -1 ? '' : part.slice(firstLineEnd + 1);
        const m = /^a\/(.*?) b\/(.*)$/.exec(header);
        const path = m ? m[2] : header.trim();
        const [additions, deletions] = countDiffLines(body);
        out.push({
            path,
            oldPath: m && m[1] !== m[2] ? m[1] : '',
            status: m && m[1] !== m[2] ? 'R' : 'M',
            binary: /^Binary files differ/m.test(body),
            additions,
            deletions,
            diff: body,
        });
    });
    return out;
}

function countDiffLines(diff) {
    let additions = 0;
    let deletions = 0;
    for (const line of diff.split('\n')) {
        if (line.startsWith('+++') || line.startsWith('---')) continue;
        if (line.startsWith('+')) additions++;
        else if (line.startsWith('-')) deletions++;
    }
    return [additions, deletions];
}

export function closeDiffView() {
    diffRequestSeq++;
    commitRequestSeq++;
    selectedDiffPath = null;
    selectedCommitHash = null;
    commitDetail = null;
    commitSelectedPath = null;
    if (dom.gitDiffViewEl) dom.gitDiffViewEl.classList.add('hidden');
    if (dom.gitDiffContentEl) dom.gitDiffContentEl.textContent = '';
    if (dom.gitCommitViewEl) dom.gitCommitViewEl.classList.add('hidden');
    if (dom.gitCommitContentEl) {
        dom.gitCommitContentEl.textContent = '';
        dom.gitCommitContentEl.dataset.renderedFor = '';
    }
    if (dom.gitCommitMetaEl) dom.gitCommitMetaEl.innerHTML = '';
    if (dom.gitCommitFilesEl) dom.gitCommitFilesEl.innerHTML = '';
    setCommitLoading(false);
    clearDiffMinimap();
    clearDiffMinimap('commit');
}

function showOpOutput(res) {
    if (!dom.gitOpOutputEl) return;
    if (!res) return;
    dom.gitOpOutputEl.classList.remove('hidden');
    if (res.success) {
        dom.gitOpOutputEl.className = 'git-op-output success';
        dom.gitOpOutputEl.textContent = res.output || 'Done.';
    } else {
        dom.gitOpOutputEl.className = 'git-op-output error';
        dom.gitOpOutputEl.textContent = res.error || res.output || 'Operation failed.';
    }
    dom.gitOpOutputEl.scrollTop = dom.gitOpOutputEl.scrollHeight;
}

export function initGitEvents() {
    addClick('btn-toggle-git', () => {
        dom.gitPanelEl.classList.toggle('hidden');
        if (!dom.gitPanelEl.classList.contains('hidden')) {
            forceGitStatusRefresh();
        }
    });

    addClick('btn-close-git', () => {
        dom.gitPanelEl.classList.add('hidden');
        setGitPanelLoading(false);
    });

    addClick('btn-git-refresh', () => {
        gitLogForceReload = true;
        forceGitStatusRefresh();
    });

    // Catch up immediately when the window becomes visible again (polling is
    // suspended while the document is hidden).
    document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'visible') {
            updateGitStatus();
        }
    });

    // Git panel actions
    addClick('btn-git-fetch', () => gitRemoteAction('fetch'));
    addClick('btn-git-pull', () => gitRemoteAction('pull'));
    addClick('btn-git-push', () => gitRemoteAction('push'));
    addClick('btn-git-commit', () => gitCommitAction());
    addClick('btn-git-stage-all', () => gitStageAllAction());
    addClick('btn-close-diff', closeDiffView);
    addClick('btn-close-commit', closeDiffView);

    document.addEventListener('keydown', (e) => {
        if (e.key !== 'Escape') return;
        if (dom.gitDiffViewEl && !dom.gitDiffViewEl.classList.contains('hidden')) closeDiffView();
        else if (dom.gitCommitViewEl && !dom.gitCommitViewEl.classList.contains('hidden')) closeDiffView();
    });

    [dom.gitDiffViewEl, dom.gitCommitViewEl].forEach(el => {
        if (!el) return;
        el.addEventListener('click', (e) => {
            if (e.target === el) closeDiffView();
        });
    });

    if (dom.gitDiffContentEl) {
        dom.gitDiffContentEl.addEventListener('scroll', () => updateDiffMinimapViewport('diff'));
    }
    if (dom.gitCommitContentEl) {
        dom.gitCommitContentEl.addEventListener('scroll', () => updateDiffMinimapViewport('commit'));
    }
    [dom.gitDiffContentEl, dom.gitCommitContentEl].forEach(el => {
        if (el) el.addEventListener('copy', handleGitDiffCopy);
    });
    // Focus the diff area when a commit opens so keyboard scrolling works
    // without clicking into it first.
    dom.gitCommitContentEl?.setAttribute('tabindex', '0');
    // Minimap click: jump proportionally. Minimap hunk segments handle their
    // own click (with stopPropagation) to land exactly on the hunk.
    [[dom.gitDiffMinimapEl, 'diff'], [dom.gitCommitMinimapEl, 'commit']].forEach(([minimap, target]) => {
        if (!minimap) return;
        minimap.addEventListener('click', (e) => {
            const { container } = getDiffMinimapParts(target);
            if (!container) return;
            const rect = minimap.getBoundingClientRect();
            if (rect.height <= 0) return;
            const ratio = (e.clientY - rect.top) / rect.height;
            container.scrollTop = Math.max(0, ratio * (container.scrollHeight - container.clientHeight));
            updateDiffMinimapViewport(target);
        });
    });
    // Alt+Down / Alt+Up: jump to the next / previous change hunk in whichever
    // diff viewer is open (commit viewer or working-tree diff viewer).
    document.addEventListener('keydown', (e) => {
        if (!e.altKey || e.ctrlKey || e.metaKey) return;
        if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
        const target = (dom.gitCommitViewEl && !dom.gitCommitViewEl.classList.contains('hidden')) ? 'commit'
            : ((dom.gitDiffViewEl && !dom.gitDiffViewEl.classList.contains('hidden')) ? 'diff' : null);
        if (!target) return;
        const { container } = getDiffMinimapParts(target);
        if (!container) return;
        const regions = collectDiffRegions(container);
        if (regions.length === 0) return;
        e.preventDefault();
        // Current hunk = the last one whose first line is at or above the
        // viewport top (plus a small tolerance), then move by one.
        const marker = container.scrollTop + 8;
        let current = -1;
        regions.forEach((region, idx) => {
            if (region.els[0].offsetTop <= marker) current = idx;
        });
        const next = e.key === 'ArrowDown' ? current + 1 : current - 1;
        if (next < 0 || next >= regions.length) return;
        jumpToDiffHunk(container, target, next + 1);
    });
    window.addEventListener('resize', () => {
        if (dom.gitDiffViewEl && dom.gitDiffContentEl && !dom.gitDiffViewEl.classList.contains('hidden')) {
            buildDiffMinimap(dom.gitDiffContentEl, 'diff');
        }
        if (dom.gitCommitViewEl && dom.gitCommitContentEl && !dom.gitCommitViewEl.classList.contains('hidden')) {
            buildDiffMinimap(dom.gitCommitContentEl, 'commit');
        }
    });

    const gitCommitInputEl = document.getElementById('git-commit-message');
    if (gitCommitInputEl) {
        gitCommitInputEl.addEventListener('keydown', (e) => {
            if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                gitCommitAction();
            }
        });
    }

    const gitBranchSelectEl = document.getElementById('git-branch-select');
    if (gitBranchSelectEl) {
        gitBranchSelectEl.addEventListener('change', async (e) => {
            const branch = e.target.value;
            const workDir = getActiveWorkDir();
            if (!workDir || !branch) return;
            try {
                const res = await callGitCheckout(workDir, branch);
                showOpOutput(res);
            } catch (err) {
                showOpOutput({ success: false, error: `Checkout failed: ${err.message || err}` });
            }
            lastBranchListKey = '';
            lastGitSignature = '';
            await updateGitStatus();
        });
    }

    initGitPanelResizer();
    initGitSectionResizer();

    const pollSelectEl = document.getElementById('git-poll-interval-select');
    if (pollSelectEl) {
        pollSelectEl.addEventListener('change', async (e) => {
            const newInterval = parseInt(e.target.value, 10) || 3;
            state.currentGitPollInterval = newInterval;
            startGitPollTimer(newInterval);
            try {
                if (window.go && window.go.main && window.go.main.App && window.go.main.App.SaveGitPollInterval) {
                    await window.go.main.App.SaveGitPollInterval(newInterval);
                } else {
                    await apiPost('/api/config/git-poll-interval', { interval: newInterval });
                }
                showToast(`Git refresh interval set to ${newInterval}s`, 'info');
            } catch (err) {
                console.error('Failed to save git poll interval:', err);
            }
        });
    }
}
