import { state } from './state.js';
import { commandForKeys, isEnabled } from './commands.js';
import { isPaneLocked } from './pane.js';
import { isMenuOpen } from './menu.js';

// --- Shortcuts ---
//
// A single handler in the capture phase takes shortcuts before the terminal
// sees them. Everything else goes to the program in the terminal, and so does a
// shortcut whose command cannot run now.

const CODE_NAMES = {
    Equal: '=', Minus: '-', Comma: ',', Period: '.', Slash: '/', Backslash: '\\', Semicolon: ';',
    Quote: "'", BracketLeft: '[', BracketRight: ']', Backquote: '`',
    ArrowLeft: 'Left', ArrowRight: 'Right', ArrowUp: 'Up', ArrowDown: 'Down', Escape: 'Esc'
};
const MODIFIERS = ['Control', 'Shift', 'Alt', 'Meta', 'AltGraph', 'CapsLock'];

// keyName describes a key press, like "Ctrl+Shift+P". It uses the physical key,
// so letters work in any input language. Returns '' for modifiers alone, input
// method composition and AltGr, which types characters but reads as Ctrl+Alt.
export function keyName(e) {
    if (e.isComposing || e.keyCode === 229 || e.metaKey || !e.code) return '';
    if (MODIFIERS.includes(e.key) || e.getModifierState('AltGraph')) return '';
    const key = CODE_NAMES[e.code] || e.code.replace(/^(Key|Digit)/, '');
    return `${e.ctrlKey ? 'Ctrl+' : ''}${e.altKey ? 'Alt+' : ''}${e.shiftKey ? 'Shift+' : ''}${key}`;
}

function onKeyDown(e) {
    const keys = keyName(e);
    const cmd = keys && commandForKeys(keys);
    if (!cmd || isMenuOpen() || document.querySelector('.modal:not(.hidden)')) return;

    const inTerminal = !!e.target.closest?.('.xterm-instance');
    if (inTerminal && isPaneLocked(state.activePaneId) && cmd.id !== 'pane.lock') return;
    const inTextField = !inTerminal && (e.target.matches?.('input, textarea, select') || e.target.isContentEditable);
    if ((inTextField && !cmd.anywhere) || !isEnabled(cmd)) return;

    e.preventDefault();
    e.stopPropagation();
    if (!e.repeat || cmd.repeats) cmd.run();
}

export function initKeybindings() {
    window.addEventListener('keydown', onKeyDown, true);
}
