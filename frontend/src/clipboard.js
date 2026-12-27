import { state } from './state.js';
import { showToast, fallbackCopyTextToClipboard } from './ui.js';

const termOf = paneId => state.activePanesMap.get(paneId)?.term;

export const hasSelection = paneId => !!termOf(paneId)?.hasSelection();

export async function copySelection(paneId) {
    const text = termOf(paneId)?.getSelection();
    if (!text) return;
    try {
        await navigator.clipboard.writeText(text);
        showToast('Copied to clipboard', 'info');
    } catch (e) {
        fallbackCopyTextToClipboard(text);
    }
}

async function readClipboard() {
    // The Wails runtime reads it without the browser's permission prompt.
    if (window.runtime?.ClipboardGetText) return window.runtime.ClipboardGetText();
    return navigator.clipboard.readText();
}

export async function pasteClipboard(paneId) {
    try {
        const text = await readClipboard();
        if (text) pasteText(paneId, text);
    } catch (e) {
        showToast('Could not read the clipboard: ' + (e.message || e), 'error');
    }
}

export function pasteText(paneId, text) {
    termOf(paneId)?.paste(text);
}
