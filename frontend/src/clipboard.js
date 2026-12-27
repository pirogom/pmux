import { state } from './state.js';
import { confirmsPaste } from './settings.js';
import { showToast, showConfirm, fallbackCopyTextToClipboard } from './ui.js';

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

const PREVIEW_LINES = 6;

// pasteText pastes like Ctrl+V. A program without bracketed paste (cmd,
// PowerShell) runs every pasted line at once, so that is confirmed first.
export async function pasteText(paneId, text) {
    // Control characters could end the bracketed paste early and run commands.
    const clean = text.replace(/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/g, '');
    const lines = clean.split(/\r\n|\r|\n/);
    if (lines.length > 1 && confirmsPaste() && !termOf(paneId)?.modes.bracketedPasteMode) {
        const preview = lines.slice(0, PREVIEW_LINES).join('\n') + (lines.length > PREVIEW_LINES ? '\n…' : '');
        const ok = await showConfirm('Paste several lines?',
            `Each line may run as a command as soon as it is pasted.\n\n${preview}`, { confirmLabel: 'Paste' });
        if (!ok) return;
    }
    termOf(paneId)?.paste(clean);
}
