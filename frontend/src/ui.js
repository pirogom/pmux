import { dom, addClick } from './dom.js';
import { apiPost } from './api.js';
import { icon, iconButton } from './icons.js';
import { state } from './state.js';
import { openMenu } from './menu.js';

// Custom UI Components: Toast Notification & Custom Confirm Modal

// escapeHtml converts a value to text safe for innerHTML interpolation.
export function escapeHtml(s) {
    return String(s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

const MAX_TOASTS = 4;
const toastTimers = new WeakMap();

export function showToast(message, type = 'info') {
    // Log to console as well
    if (type === 'error') {
        console.error(`[pmux error] ${message}`);
    } else if (type === 'warning') {
        console.warn(`[pmux warn] ${message}`);
    } else {
        console.log(`[pmux info] ${message}`);
    }

    if (!dom.toastContainerEl) return;
    const text = String(message);
    const key = `${type}:${text}`;
    let toast = [...dom.toastContainerEl.children].find(el => el.dataset.key === key);
    if (toast) {
        // The same message again: count it instead of stacking copies.
        const count = toast.querySelector('.toast-count');
        count.textContent = Number(count.textContent || 1) + 1;
    } else {
        toast = createToast(type, text);
        toast.dataset.key = key;
        dom.toastContainerEl.appendChild(toast);
        while (dom.toastContainerEl.children.length > MAX_TOASTS) dom.toastContainerEl.firstChild.remove();
    }
    clearTimeout(toastTimers.get(toast));
    toastTimers.set(toast, setTimeout(() => toast.remove(), type === 'error' || type === 'warning' ? 8000 : 3000));
}

function createToast(type, text) {
    const toast = document.createElement('div');
    toast.className = `toast ${type}`;
    toast.setAttribute('role', type === 'error' ? 'alert' : 'status');
    const iconName = { error: 'circle-x', success: 'circle-check', warning: 'triangle-alert' }[type] || 'info';
    // Build nodes instead of innerHTML: messages embed session names and
    // server error text, which must never be parsed as markup.
    const textEl = document.createElement('span');
    textEl.className = 'toast-text';
    textEl.textContent = text;
    const count = document.createElement('span');
    count.className = 'toast-count';
    const close = iconButton('x', 'Dismiss', 'icon-btn-small');
    close.addEventListener('click', () => toast.remove());
    toast.append(icon(iconName), textEl, count, close);
    return toast;
}

// --- Focus & Modals ---

export function focusActiveTerminal() {
    state.activePanesMap.get(state.activePaneId)?.term.focus();
}

const FOCUSABLE = 'button, input, select, textarea, [tabindex="0"], [contenteditable="true"]';
const openModals = []; // bottom to top: { el, close, restore }

// markOpen shows on its toolbar button whether a panel is open.
export function markOpen(panelEl, open) {
    document.querySelector(`[data-panel="${panelEl.id}"]`)?.setAttribute('aria-pressed', String(open));
}

// openModal shows a modal and puts the keyboard into it. close is called for
// Escape and, with backdrop, for a click beside the dialog.
export function openModal(el, close, { focus = null, backdrop = false } = {}) {
    if (openModals.some(m => m.el === el)) return;
    openModals.push({ el, close, restore: document.activeElement });
    el.classList.remove('hidden');
    el.onmousedown = backdrop ? (e) => { if (e.target === el) close(); } : null;
    markOpen(el, true);
    const target = focus
        || el.querySelector('.modal-body input:not([type="checkbox"]), .modal-body textarea')
        || el.querySelector('.modal-footer .btn-primary') || el.querySelector('button');
    target?.focus();
}

export function closeModal(el) {
    el.classList.add('hidden');
    const index = openModals.findIndex(m => m.el === el);
    if (index === -1) return;
    const [{ restore }] = openModals.splice(index, 1);
    markOpen(el, false);
    // Return to what was in use: a dialog below, a text field, or the terminal.
    if (restore?.isConnected && (restore.closest('.modal') || restore.matches('input, textarea'))) restore.focus();
    else focusActiveTerminal();
}

function onModalKey(e) {
    const top = openModals[openModals.length - 1];
    if (!top || e.defaultPrevented || e.isComposing) return;
    // Enter still held down from the menu or palette that opened the dialog
    // must not answer it.
    if (e.repeat && e.key === 'Enter' && e.target.matches('button, input')) {
        e.preventDefault();
        return;
    }
    if (e.key === 'Escape') {
        e.preventDefault();
        top.close();
    } else if (e.key === 'Enter' && e.target.matches('input:not([type="checkbox"])')) {
        const ok = top.el.querySelector('.modal-footer .btn-primary, .modal-footer .btn-danger');
        if (!ok) return;
        e.preventDefault();
        ok.click();
    } else if (e.key === 'Tab') {
        const items = [...top.el.querySelectorAll(FOCUSABLE)].filter(el => !el.disabled && el.offsetParent !== null);
        if (items.length === 0) return;
        const index = items.indexOf(document.activeElement);
        const edge = e.shiftKey ? 0 : items.length - 1;
        if (index !== -1 && index !== edge) return;
        e.preventDefault();
        items[e.shiftKey ? items.length - 1 : 0].focus();
    }
}

// makeActivatable lets the keyboard use a list row that reacts to clicks.
export function makeActivatable(el) {
    el.tabIndex = 0;
    el.addEventListener('keydown', (e) => {
        if (e.target !== el || (e.key !== 'Enter' && e.key !== ' ')) return;
        e.preventDefault();
        el.click();
    });
}

export function fallbackCopyTextToClipboard(text) {
    const textArea = document.createElement('textarea');
    textArea.value = text;
    textArea.style.top = '0';
    textArea.style.left = '0';
    textArea.style.position = 'fixed';
    textArea.style.opacity = '0';
    document.body.appendChild(textArea);
    textArea.focus();
    textArea.select();
    try {
        const successful = document.execCommand('copy');
        if (successful) {
            showToast('Copied to clipboard', 'info');
        } else {
            showToast('Failed to copy text', 'error');
        }
    } catch (err) {
        showToast('Failed to copy text: ' + err, 'error');
    }
    document.body.removeChild(textArea);
}

// Confirmations waiting for the one on screen.
let confirmQueue = Promise.resolve();

export function showConfirm(title, message, options = {}) {
    const result = confirmQueue.then(() => askConfirm(title, message, options));
    confirmQueue = result;
    return result;
}

function askConfirm(title, message, { confirmLabel = 'Confirm', danger = false, focusCancel = false }) {
    return new Promise((resolve) => {
        dom.confirmTitleEl.textContent = title;
        dom.confirmMessageEl.textContent = message;
        dom.btnConfirmOk.textContent = confirmLabel;
        dom.btnConfirmOk.className = `btn ${danger ? 'btn-danger' : 'btn-primary'}`;
        const finish = (ok) => {
            closeModal(dom.confirmModalEl);
            resolve(ok);
        };
        dom.btnConfirmOk.onclick = () => finish(true);
        dom.btnConfirmCancel.onclick = () => finish(false);
        openModal(dom.confirmModalEl, () => finish(false), { focus: focusCancel ? dom.btnConfirmCancel : dom.btnConfirmOk });
    });
}

export function openShutdownModal() {
    // Default focus to Cancel so an accidental Enter cannot shut down.
    openModal(dom.shutdownModalEl, closeShutdownModal, { focus: dom.btnCancelShutdown, backdrop: true });
}

export function closeShutdownModal() {
    closeModal(dom.shutdownModalEl);
}

export async function executeShutdown() {
    // Second confirmation: make sure the user knows all sessions will end.
    const confirmed = await showConfirm(
        'Confirm Shutdown',
        'All sessions and running processes managed by pmux will be terminated completely. Continue?',
        { danger: true, confirmLabel: 'Shut down', focusCancel: true }
    );
    if (!confirmed) return;
    closeShutdownModal();
    showToast('Shutting down pmux server and clients...', 'info');
    try {
        if (window.go && window.go.main && window.go.main.App && window.go.main.App.KillServer) {
            await window.go.main.App.KillServer();
        } else {
            await apiPost('/api/server/kill');
        }
    } catch (err) {
        console.warn('KillServer error / already closing:', err);
    }
}

export function initUiEvents() {
    addClick('btn-power-menu', () => {
        const items = [];
        if (window.go?.main?.App?.QuitApp) {
            items.push({ icon: 'x', label: 'Close window (sessions keep running)', run: () => window.go.main.App.QuitApp() });
        }
        items.push({ icon: 'power', label: 'Shut down server…', danger: true, run: openShutdownModal });
        openMenu(items, { anchor: document.getElementById('btn-power-menu') });
    });
    addClick('btn-cancel-shutdown', closeShutdownModal);
    addClick('btn-close-shutdown-modal', closeShutdownModal);

    if (dom.btnConfirmShutdown) {
        dom.btnConfirmShutdown.addEventListener('click', executeShutdown);
    }

    window.addEventListener('keydown', onModalKey);
}
