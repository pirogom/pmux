import { setIcon } from './icons.js';
import { isMenuOpen } from './menu.js';
import { focusActiveTerminal } from './ui.js';

// --- Sidebar visibility ---
//
// The sidebar is either docked beside the terminals (and can be collapsed) or
// hides itself: it then lies over the terminals, so that showing it never
// resizes them, and appears while the mouse is at the left edge of the window.

const COLLAPSED_KEY = 'pmux_sidebar_collapsed';
const AUTOHIDE_KEY = 'pmux_sidebar_autohide';
const EDGE = 4;          // px from the left edge of the window that show it
const HIDE_DELAY = 300;  // ms outside it before it hides

const appEl = document.getElementById('app');
const sidebarEl = document.getElementById('sidebar');

let hideTimer = null;

const isAutoHide = () => appEl.classList.contains('sidebar-autohide');
const isShown = () => sidebarEl.classList.contains('peek');

// Leaving the sidebar must not take away what is still being used.
const isInUse = () => isMenuOpen()
    || document.body.classList.contains('resizing-sidebar')
    // A profile or folder being dragged: no mouse moves arrive meanwhile.
    || !!sidebarEl.querySelector('.dragging')
    || (sidebarEl.contains(document.activeElement) && document.activeElement.matches('input'));

function cancelHide() {
    clearTimeout(hideTimer);
    hideTimer = null;
}

function show() {
    cancelHide();
    sidebarEl.classList.add('peek');
}

// A dialog would cover it.
function showAtEdge() {
    if (!document.querySelector('.modal:not(.hidden)')) show();
}

function hide() {
    cancelHide();
    // A hidden element cannot keep the keyboard.
    const hadFocus = sidebarEl.contains(document.activeElement);
    sidebarEl.classList.remove('peek');
    if (hadFocus) focusActiveTerminal();
}

function scheduleHide() {
    if (hideTimer) return;
    hideTimer = setTimeout(() => {
        hideTimer = null;
        // Still in use: ask again, as the mouse may rest from here on.
        if (isInUse()) scheduleHide();
        else hide();
    }, HIDE_DELAY);
}

function setCollapsed(collapsed) {
    sidebarEl.classList.toggle('collapsed', collapsed);
    localStorage.setItem(COLLAPSED_KEY, String(collapsed));
}

function setAutoHide(on) {
    // Turned on with the mouse on the sidebar, it stays until the mouse leaves.
    const hovered = sidebarEl.matches(':hover');
    hide();
    appEl.classList.toggle('sidebar-autohide', on);
    localStorage.setItem(AUTOHIDE_KEY, String(on));
    if (on && hovered) show();

    const button = document.getElementById('btn-sidebar-autohide');
    button.setAttribute('aria-pressed', String(on));
    setIcon(button, on ? 'pin-off' : 'pin');
}

// toggleSidebar collapses or expands the docked sidebar. One that hides itself
// is docked again.
export function toggleSidebar() {
    if (isAutoHide()) {
        setAutoHide(false);
        setCollapsed(false);
    } else {
        setCollapsed(!sidebarEl.classList.contains('collapsed'));
    }
}

export function toggleSidebarAutoHide() {
    const on = !isAutoHide();
    if (on) setCollapsed(false);
    setAutoHide(on);
}

export function initSidebar() {
    if (localStorage.getItem(COLLAPSED_KEY) === 'true') setCollapsed(true);
    setAutoHide(localStorage.getItem(AUTOHIDE_KEY) === 'true');

    window.addEventListener('mousemove', (e) => {
        if (!isAutoHide()) return;
        if (!isShown()) {
            // Not while a button is held: that is a text selection or a drag.
            if (e.buttons === 0 && e.clientX <= EDGE) showAtEdge();
        } else if (e.clientX <= sidebarEl.offsetWidth) {
            cancelHide();
        } else {
            scheduleHide();
        }
    }, true);

    // A fast move can leave the window without a mouse move at the edge.
    document.documentElement.addEventListener('mouseleave', (e) => {
        if (!isAutoHide()) return;
        if (e.clientX <= EDGE) {
            if (e.buttons === 0) showAtEdge();
        } else if (isShown()) {
            scheduleHide();
        }
    });

    // With the mouse gone past the left edge no move would hide it, so going
    // back to work does.
    window.addEventListener('blur', () => {
        if (isShown()) scheduleHide();
    });
    window.addEventListener('keydown', (e) => {
        if (isShown() && !sidebarEl.matches(':hover') && e.target.closest?.('.pane-element')) hide();
    }, true);
}
