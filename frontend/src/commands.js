import { state, getActiveTab, layoutLeafIds } from './state.js';
import { showToast, openShutdownModal } from './ui.js';
import {
    splitCurrentPane, hidePane, restoreAllPanes, getActiveHiddenPaneIds, startEditingSessionTitle,
    closeSession, redrawPanes
} from './workspace.js';
import { toggleSidebar, toggleSidebarAutoHide } from './sidebar.js';
import { toggleZoom, neighborPaneId, focusNeighbor, confirmClose, togglePaneLock, clearScrollback } from './pane.js';
import { createTab, closeTab, cycleTab, selectTab, renameActiveTab } from './tabs.js';
import { copySelection, pasteClipboard, hasSelection } from './clipboard.js';
import { openSearch } from './search.js';
import { toggleGitPanel, toggleGitAutoHide, openWorkFolder } from './git.js';
import { openTodoModal } from './todo.js';
import { openNoteModal } from './note.js';
import { openSSHManager } from './ssh.js';
import { openProfileModal } from './profiles.js';
import { openPalette } from './palette.js';
import { openSettings, changeFontSize } from './settings.js';

// --- Commands ---
//
// The one list behind shortcuts, the palette, tooltips and menus.
//   keys       default shortcut (see keyName in keybindings.js)
//   isEnabled  whether run would do something now. A shortcut whose command
//              cannot run is left to the program in the terminal.
//   anywhere   the shortcut also works while typing in a text field
//   repeats    runs again while the shortcut is held down
//   hidden     not listed in the palette

const pane = () => state.activeSession?.panes[state.activePaneId];
const terminal = () => state.activePanesMap.get(state.activePaneId)?.term;
const hasSession = () => !!state.activeSession;
const tabs = () => state.activeSession?.tabs || [];
const visiblePanes = () => layoutLeafIds(getActiveTab(state.activeSession)?.layout)
    .filter(id => document.getElementById(`pane-box-${id}`));

const focusCommand = (id, title, key, keys) => ({
    id, title, icon: 'arrow-left-right', keys, hidden: true, repeats: true,
    isEnabled: () => !!pane() && !!neighborPaneId(state.activePaneId, key),
    run: () => focusNeighbor(key)
});

export const commands = [
    { id: 'palette.show', title: 'Command palette', icon: 'square-chevron-right', keys: 'Ctrl+Shift+P', anywhere: true, hidden: true, run: openPalette },

    { id: 'tab.new', title: 'New tab', icon: 'plus', keys: 'Ctrl+Shift+T', isEnabled: hasSession, run: createTab },
    { id: 'tab.close', title: 'Close tab', icon: 'x', isEnabled: () => tabs().length > 1, run: () => closeTab(getActiveTab(state.activeSession).id) },
    { id: 'tab.rename', title: 'Rename tab', icon: 'pencil', isEnabled: hasSession, run: renameActiveTab },
    { id: 'tab.next', title: 'Next tab', icon: 'app-window', keys: 'Ctrl+Tab', repeats: true, isEnabled: () => tabs().length > 1, run: () => cycleTab(1) },
    { id: 'tab.previous', title: 'Previous tab', icon: 'app-window', keys: 'Ctrl+Shift+Tab', repeats: true, isEnabled: () => tabs().length > 1, run: () => cycleTab(-1) },
    ...[1, 2, 3, 4, 5, 6, 7, 8].map(n => ({
        id: `tab.${n}`, title: `Go to tab ${n}`, icon: 'app-window', keys: `Ctrl+Alt+${n}`, hidden: true,
        isEnabled: () => tabs().length >= n, run: () => selectTab(tabs()[n - 1].id)
    })),
    {
        id: 'tab.last', title: 'Go to last tab', icon: 'app-window', keys: 'Ctrl+Alt+9', hidden: true,
        isEnabled: hasSession, run: () => selectTab(tabs()[tabs().length - 1].id)
    },

    { id: 'pane.splitRight', title: 'Split right', icon: 'columns-2', keys: 'Alt+Shift+=', isEnabled: () => !!pane(), run: () => splitCurrentPane('vertical') },
    { id: 'pane.splitDown', title: 'Split down', icon: 'rows-2', keys: 'Alt+Shift+-', isEnabled: () => !!pane(), run: () => splitCurrentPane('horizontal') },
    { id: 'pane.close', title: 'Close pane', icon: 'x', keys: 'Ctrl+Shift+W', isEnabled: () => !!pane(), run: () => confirmClose(state.activeSession.id, state.activePaneId) },
    { id: 'pane.zoom', title: 'Zoom or unzoom pane', icon: 'maximize-2', keys: 'Ctrl+Shift+Enter', isEnabled: () => !!pane() && (visiblePanes().length > 1 || !!state.zoomed[getActiveTab(state.activeSession)?.id]), run: () => toggleZoom(state.activePaneId) },
    { id: 'pane.hide', title: 'Hide pane', icon: 'eye-off', isEnabled: () => !!pane(), run: () => hidePane(state.activePaneId) },
    { id: 'pane.showAll', title: 'Show hidden panes', icon: 'eye', isEnabled: () => getActiveHiddenPaneIds().length > 0, run: restoreAllPanes },
    focusCommand('pane.focusLeft', 'Focus pane to the left', 'ArrowLeft', 'Alt+Left'),
    focusCommand('pane.focusRight', 'Focus pane to the right', 'ArrowRight', 'Alt+Right'),
    focusCommand('pane.focusUp', 'Focus pane above', 'ArrowUp', 'Alt+Up'),
    focusCommand('pane.focusDown', 'Focus pane below', 'ArrowDown', 'Alt+Down'),
    { id: 'pane.lock', title: 'Send all keys to this pane (on/off)', icon: 'lock', keys: 'Ctrl+Shift+L', isEnabled: () => !!pane(), run: () => togglePaneLock(state.activePaneId) },

    { id: 'terminal.copy', title: 'Copy selection', icon: 'copy', keys: 'Ctrl+Shift+C', isEnabled: () => hasSelection(state.activePaneId), run: () => copySelection(state.activePaneId) },
    { id: 'terminal.paste', title: 'Paste', icon: 'clipboard-paste', keys: 'Ctrl+Shift+V', isEnabled: () => !!pane(), run: () => pasteClipboard(state.activePaneId) },
    { id: 'terminal.selectAll', title: 'Select all', icon: 'text-select', isEnabled: () => !!terminal(), run: () => terminal().selectAll() },
    { id: 'terminal.search', title: 'Find in terminal', icon: 'search', keys: 'Ctrl+Shift+F', anywhere: true, isEnabled: () => !!terminal(), run: () => openSearch(state.activePaneId) },
    { id: 'terminal.clearScrollback', title: 'Clear scrollback', icon: 'eraser', isEnabled: () => terminal()?.buffer.active.baseY > 0, run: () => clearScrollback(state.activePaneId) },
    { id: 'terminal.redraw', title: 'Redraw terminals', icon: 'refresh-cw', isEnabled: hasSession, run: redrawPanes },

    { id: 'session.rename', title: 'Rename session', icon: 'pencil', isEnabled: hasSession, run: startEditingSessionTitle },
    { id: 'session.openFolder', title: 'Open work folder', icon: 'folder-open', isEnabled: () => !!pane(), run: openWorkFolder },
    { id: 'session.close', title: 'Close session', icon: 'x', isEnabled: hasSession, run: () => closeSession(state.activeSession.id, state.activeSession.name) },

    { id: 'view.sidebar', title: 'Toggle sidebar', icon: 'panel-left', run: toggleSidebar },
    { id: 'view.sidebarAutoHide', title: 'Auto-hide sidebar (on/off)', icon: 'pin', run: toggleSidebarAutoHide },
    { id: 'view.git', title: 'Toggle Git panel', icon: 'git-branch', run: toggleGitPanel },
    { id: 'view.gitAutoHide', title: 'Auto-hide Git panel (on/off)', icon: 'pin', run: toggleGitAutoHide },
    { id: 'view.todo', title: 'Todo list', icon: 'list-todo', isEnabled: () => !!pane(), run: openTodoModal },
    { id: 'view.notes', title: 'Notes', icon: 'notebook-pen', isEnabled: () => !!pane(), run: openNoteModal },
    { id: 'view.ssh', title: 'SSH manager', icon: 'server', isEnabled: () => !!pane(), run: () => openSSHManager(state.activeSession.id, state.activePaneId) },
    { id: 'font.increase', title: 'Increase font size', icon: 'plus', run: () => changeFontSize(1) },
    { id: 'font.decrease', title: 'Decrease font size', icon: 'minus', run: () => changeFontSize(-1) },
    { id: 'font.reset', title: 'Reset font size', icon: 'rotate-ccw', run: () => changeFontSize(0) },
    { id: 'profile.new', title: 'New profile', icon: 'plus', run: () => openProfileModal() },
    { id: 'app.settings', title: 'Settings', icon: 'settings', keys: 'Ctrl+,', run: openSettings },
    { id: 'app.shutdown', title: 'Shut down server…', icon: 'power', run: openShutdownModal }
];

const byId = new Map(commands.map(c => [c.id, c]));
export const commandById = id => byId.get(id);

export const isEnabled = cmd => !cmd.isEnabled || cmd.isEnabled();

// --- Shortcuts of the commands ---

// Changed shortcuts by command id; an empty string removes the shortcut.
let overrides = {};
let byKeys = new Map();

export function setShortcutOverrides(next) {
    overrides = next || {};
    byKeys = new Map();
    commands.forEach(c => {
        const keys = keysFor(c.id);
        if (keys && !byKeys.has(keys)) byKeys.set(keys, c);
    });
    refreshShortcutHints();
}

export const keysFor = id => overrides[id] ?? byId.get(id)?.keys ?? '';
export const commandForKeys = keys => byKeys.get(keys);

// menuItem builds the menu entry of a command, for the active pane.
export function menuItem(id) {
    const cmd = byId.get(id);
    return { icon: cmd.icon, label: cmd.title, hint: keysFor(id), disabled: !isEnabled(cmd), run: cmd.run };
}

// withKeys appends the shortcut of a command to a tooltip.
export function withKeys(label, id) {
    const keys = keysFor(id);
    return keys ? `${label} (${keys})` : label;
}

function refreshShortcutHints() {
    document.querySelectorAll('[data-command]').forEach(el => {
        el.title = withKeys(byId.get(el.dataset.command).title, el.dataset.command);
    });
}

// initCommands connects the buttons marked with data-command.
export function initCommands() {
    setShortcutOverrides({});
    document.querySelectorAll('[data-command]').forEach(el => {
        const cmd = byId.get(el.dataset.command);
        el.setAttribute('aria-label', cmd.title);
        el.addEventListener('click', () => {
            if (isEnabled(cmd)) cmd.run();
            else showToast(`${cmd.title}: no active terminal`, 'info');
        });
    });
}
