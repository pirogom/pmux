import { icon } from './icons.js';
import { focusActiveTerminal } from './ui.js';

// --- Popup Menus ---
//
// One menu is open at a time. It is operated with the arrow keys, Home/End,
// Enter and Escape as well as with the mouse.

let current = null; // { el, anchor, cleanup }

export const isMenuOpen = () => !!current;

export function closeMenu(restoreFocus = false) {
    if (!current) return;
    const { el, anchor, cleanup } = current;
    current = null;
    cleanup();
    el.remove();
    anchor?.setAttribute('aria-expanded', 'false');
    if (restoreFocus) focusActiveTerminal();
}

function createItem(item) {
    if (item.header) {
        const el = document.createElement('div');
        el.className = 'menu-header';
        el.textContent = item.header;
        return el;
    }
    if (item.separator) {
        const el = document.createElement('div');
        el.className = 'menu-separator';
        el.setAttribute('role', 'separator');
        return el;
    }
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'menu-item';
    btn.classList.toggle('danger', !!item.danger);
    btn.setAttribute('role', 'menuitem');
    btn.disabled = !!item.disabled;
    if (item.icon) btn.appendChild(icon(item.icon, 14));
    // Labels carry pane, tab and folder names: text only, never HTML.
    const label = document.createElement('span');
    label.className = 'menu-label';
    label.textContent = item.label;
    btn.appendChild(label);
    if (item.hint) {
        const hint = document.createElement('span');
        hint.className = 'menu-hint';
        hint.textContent = item.hint;
        btn.appendChild(hint);
    }
    btn.addEventListener('click', () => {
        closeMenu(true);
        item.run();
    });
    return btn;
}

// openMenu shows items ({icon, label, hint, disabled, danger, run}, {header}
// or {separator}) at a point, or below its anchor button. Using the anchor
// again closes the menu.
export function openMenu(items, { anchor = null, x = 0, y = 0 } = {}) {
    if (anchor && current?.anchor === anchor) {
        closeMenu(true);
        return;
    }
    closeMenu();

    const el = document.createElement('div');
    el.className = 'menu';
    el.setAttribute('role', 'menu');
    el.append(...items.map(createItem));
    document.body.appendChild(el);

    const size = el.getBoundingClientRect();
    if (anchor) {
        const r = anchor.getBoundingClientRect();
        x = r.left + size.width > window.innerWidth - 4 ? r.right - size.width : r.left;
        y = r.bottom + 4 + size.height > window.innerHeight ? r.top - size.height - 4 : r.bottom + 4;
        anchor.setAttribute('aria-expanded', 'true');
    }
    el.style.left = `${Math.max(4, Math.min(x, window.innerWidth - size.width - 4))}px`;
    el.style.top = `${Math.max(4, Math.min(y, window.innerHeight - size.height - 4))}px`;

    const buttons = [...el.querySelectorAll('.menu-item:not(:disabled)')];
    const onMouseDown = (e) => {
        if (!el.contains(e.target) && !anchor?.contains(e.target)) closeMenu();
    };
    // Capture phase: while the menu is open no key reaches a terminal.
    const onKeyDown = (e) => {
        const index = buttons.indexOf(document.activeElement);
        const target = {
            ArrowDown: buttons[(index + 1) % buttons.length],
            ArrowUp: buttons[(index <= 0 ? buttons.length : index) - 1],
            Home: buttons[0],
            End: buttons[buttons.length - 1]
        }[e.key];
        if (target) target.focus();
        else if (e.key === 'Escape' || e.key === 'Tab') closeMenu(true);
        else if ((e.key === 'Enter' || e.key === ' ') && index !== -1) buttons[index].click();
        else if (e.key === 'Control' || e.key === 'Shift' || e.key === 'Alt') return;
        e.preventDefault();
        e.stopPropagation();
    };
    const onBlur = () => closeMenu();
    window.addEventListener('mousedown', onMouseDown, true);
    window.addEventListener('keydown', onKeyDown, true);
    window.addEventListener('blur', onBlur);
    current = {
        el,
        anchor,
        cleanup: () => {
            window.removeEventListener('mousedown', onMouseDown, true);
            window.removeEventListener('keydown', onKeyDown, true);
            window.removeEventListener('blur', onBlur);
        }
    };
    el.tabIndex = -1;
    el.focus();
}
