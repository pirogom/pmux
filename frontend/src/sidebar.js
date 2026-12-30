import { setIcon } from './icons.js';
import { isMenuOpen } from './menu.js';
import { focusActiveTerminal } from './ui.js';

// --- Sidebar visibility ---
//
// Each sidebar is either docked beside the terminals (and can be collapsed) or
// hides itself: it then lies over the terminals, so that showing it never
// resizes them, and appears while the mouse is at its edge of the window.

const EDGE = 4;          // px from the window edge that show it
const HIDE_DELAY = 300;  // ms outside it before it hides

const appEl = document.getElementById('app');

function createAutoHideSidebar({
    panelEl,
    side,
    collapsedClass,
    autoHideClass,
    collapsedKey,
    autoHideKey,
    defaultCollapsed = false,
    autoHideButtonId,
    isInUse,
    onShow,
    onHide,
    onVisibilityChange,
}) {
    let hideTimer = null;
    let initialized = false;

    const isAutoHide = () => appEl.classList.contains(autoHideClass);
    const isShown = () => panelEl.classList.contains('peek');
    const isCollapsed = () => panelEl.classList.contains(collapsedClass);
    const isVisible = () => !isCollapsed() && (!isAutoHide() || isShown());

    const atEdge = (clientX) => side === 'left'
        ? clientX <= EDGE
        : clientX >= window.innerWidth - EDGE;

    const insidePanel = (clientX) => side === 'left'
        ? clientX <= panelEl.offsetWidth
        : clientX >= window.innerWidth - panelEl.offsetWidth;

    function cancelHide() {
        clearTimeout(hideTimer);
        hideTimer = null;
    }

    function show() {
        cancelHide();
        const wasShown = isShown();
        panelEl.classList.add('peek');
        if (!wasShown) {
            onShow?.();
            onVisibilityChange?.(isVisible());
        }
    }

    // A dialog would cover it.
    function showAtEdge() {
        if (!document.querySelector('.modal:not(.hidden)')) show();
    }

    function hide() {
        cancelHide();
        const wasShown = isShown();
        // A hidden element cannot keep the keyboard.
        const hadFocus = panelEl.contains(document.activeElement);
        panelEl.classList.remove('peek');
        if (hadFocus) focusActiveTerminal();
        if (wasShown) {
            onHide?.();
            onVisibilityChange?.(isVisible());
        }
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

    function setCollapsed(collapsed, { notify = true } = {}) {
        const wasVisible = isVisible();
        panelEl.classList.toggle(collapsedClass, collapsed);
        localStorage.setItem(collapsedKey, String(collapsed));
        const nowVisible = isVisible();
        if (!nowVisible && panelEl.contains(document.activeElement)) {
            focusActiveTerminal();
        }
        if (!notify) return;
        if (nowVisible && !wasVisible) onShow?.();
        else if (!nowVisible && wasVisible) onHide?.();
        onVisibilityChange?.(nowVisible);
    }

    function setAutoHide(on, { notify = true } = {}) {
        const wasVisible = isVisible();
        // Turned on with the mouse on the sidebar, it stays until the mouse leaves.
        const hovered = !isCollapsed() && panelEl.matches(':hover');
        cancelHide();
        if (on) {
            appEl.classList.add(autoHideClass);
            panelEl.classList.toggle('peek', hovered);
        } else {
            panelEl.classList.remove('peek');
            appEl.classList.remove(autoHideClass);
        }
        if (!isVisible() && panelEl.contains(document.activeElement)) {
            focusActiveTerminal();
        }
        localStorage.setItem(autoHideKey, String(on));

        const button = document.getElementById(autoHideButtonId);
        if (button) {
            button.setAttribute('aria-pressed', String(on));
            setIcon(button, on ? 'pin-off' : 'pin');
        }
        const nowVisible = isVisible();
        if (notify) {
            if (nowVisible && !wasVisible) onShow?.();
            else if (!nowVisible && wasVisible) onHide?.();
        }
        onVisibilityChange?.(nowVisible);
    }

    // toggle collapses or expands the docked sidebar. When auto-hide is enabled,
    // it pops the sidebar in or out without changing the auto-hide state.
    function toggle() {
        if (isAutoHide()) {
            if (isShown()) hide();
            else show();
        } else {
            setCollapsed(!isCollapsed());
        }
    }

    function toggleAutoHide() {
        const on = !isAutoHide();
        if (on) {
            setAutoHide(true);
            setCollapsed(false, { notify: false });
        } else {
            setAutoHide(false);
        }
    }

    function close() {
        if (isAutoHide()) setAutoHide(false, { notify: false });
        setCollapsed(true);
    }

    function init() {
        if (initialized || !panelEl) return;
        initialized = true;

        const savedCollapsed = localStorage.getItem(collapsedKey);
        const collapsed = savedCollapsed === null ? defaultCollapsed : savedCollapsed === 'true';
        const autoHide = localStorage.getItem(autoHideKey) === 'true';

        setCollapsed(autoHide ? false : collapsed, { notify: false });
        setAutoHide(autoHide, { notify: false });

        window.addEventListener('mousemove', (e) => {
            if (!isAutoHide()) return;
            if (!isShown()) {
                // Not while a button is held: that is a text selection or a drag.
                if (e.buttons === 0 && atEdge(e.clientX)) showAtEdge();
            } else if (insidePanel(e.clientX)) {
                cancelHide();
            } else {
                scheduleHide();
            }
        }, true);

        // A fast move can leave the window without a mouse move at the edge.
        document.documentElement.addEventListener('mouseleave', (e) => {
            if (!isAutoHide()) return;
            if (atEdge(e.clientX)) {
                if (e.buttons === 0) showAtEdge();
            } else if (isShown()) {
                scheduleHide();
            }
        });

        // With the mouse gone past the edge no move would hide it, so going
        // back to work does.
        window.addEventListener('blur', () => {
            if (isShown()) scheduleHide();
        });
        window.addEventListener('keydown', (e) => {
            if (!e.defaultPrevented && isShown() && !panelEl.matches(':hover') && e.target.closest?.('.pane-element')) hide();
        }, true);
    }

    return { init, toggle, toggleAutoHide, close, isVisible };
}

// --- Left Sidebar (Profiles & Sessions) ---

const sidebarEl = document.getElementById('sidebar');

const leftSidebar = createAutoHideSidebar({
    panelEl: sidebarEl,
    side: 'left',
    collapsedClass: 'collapsed',
    autoHideClass: 'sidebar-autohide',
    collapsedKey: 'pmux_sidebar_collapsed',
    autoHideKey: 'pmux_sidebar_autohide',
    defaultCollapsed: false,
    autoHideButtonId: 'btn-sidebar-autohide',
    // Leaving the sidebar must not take away what is still being used.
    isInUse: () => isMenuOpen()
        || document.body.classList.contains('resizing-sidebar')
        // A profile or folder being dragged: no mouse moves arrive meanwhile.
        || !!sidebarEl.querySelector('.dragging')
        || (sidebarEl.contains(document.activeElement) && document.activeElement.matches('input')),
});

export const toggleSidebar = () => leftSidebar.toggle();
export const toggleSidebarAutoHide = () => leftSidebar.toggleAutoHide();
export const initSidebar = () => leftSidebar.init();

// --- Right Sidebar (Git) ---

let gitSidebar = null;

export function initGitSidebar({ onShow, onHide, onVisibilityChange } = {}) {
    const gitPanelEl = document.getElementById('git-panel');
    if (!gitPanelEl) return;
    gitSidebar = createAutoHideSidebar({
        panelEl: gitPanelEl,
        side: 'right',
        collapsedClass: 'hidden',
        autoHideClass: 'git-autohide',
        collapsedKey: 'pmux_git_collapsed',
        autoHideKey: 'pmux_git_autohide',
        defaultCollapsed: true,
        autoHideButtonId: 'btn-git-autohide',
        isInUse: () => isMenuOpen()
            || document.body.classList.contains('resizing-git-panel')
            || !!gitPanelEl.querySelector('.dragging')
            || (gitPanelEl.contains(document.activeElement) && document.activeElement.matches('input, select, textarea')),
        onShow,
        onHide,
        onVisibilityChange,
    });
    gitSidebar.init();
}

export const toggleGitSidebar = () => gitSidebar?.toggle();
export const toggleGitSidebarAutoHide = () => gitSidebar?.toggleAutoHide();
export const closeGitSidebar = () => gitSidebar?.close();
export const isGitSidebarVisible = () => gitSidebar ? gitSidebar.isVisible() : false;
