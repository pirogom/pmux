// Lucide icons (https://lucide.dev). Import each icon by name so that only the
// ones in use are bundled.
import {
    AppWindow, ArrowDown, ArrowDownToLine, ArrowLeftRight, ArrowUp, ArrowUpFromLine,
    Baseline, Bell, Bold, CaseSensitive, Check, ChevronDown, ChevronRight, ChevronsUpDown,
    Circle, CircleCheck, CircleX, ClipboardPaste, CloudDownload, Columns2, Copy,
    Download, Ellipsis, Eraser, Eye, EyeOff, FileDiff, Flag, Folder, FolderOpen,
    FolderPlus, GitBranch, Highlighter, Info, Italic, Keyboard, Link, List,
    ListOrdered, ListTodo, Lock, Maximize2, Minimize2, Minus, NotebookPen, PanelLeft,
    Pencil, Pin, PinOff, Plus, Power, RefreshCw, Regex, RemoveFormatting, RotateCcw, Rows2, Search,
    Server, Settings, SquareChevronRight, SquareCode, SquareTerminal, Strikethrough, Terminal,
    TextAlignCenter, TextAlignEnd, TextAlignJustify, TextAlignStart, TextQuote,
    TextSelect, Trash2, TriangleAlert, Underline, Upload, X, Zap
} from 'lucide';

const ICONS = {
    'app-window': AppWindow, 'arrow-down': ArrowDown, 'arrow-down-to-line': ArrowDownToLine,
    'arrow-left-right': ArrowLeftRight, 'arrow-up': ArrowUp, 'arrow-up-from-line': ArrowUpFromLine,
    baseline: Baseline, bell: Bell, bold: Bold, 'case-sensitive': CaseSensitive, check: Check,
    'chevron-down': ChevronDown, 'chevron-right': ChevronRight, 'chevrons-up-down': ChevronsUpDown,
    circle: Circle, 'circle-check': CircleCheck, 'circle-x': CircleX,
    'clipboard-paste': ClipboardPaste, 'cloud-download': CloudDownload, 'columns-2': Columns2,
    copy: Copy, download: Download, ellipsis: Ellipsis, eraser: Eraser,
    eye: Eye, 'eye-off': EyeOff, 'file-diff': FileDiff, flag: Flag, folder: Folder,
    'folder-open': FolderOpen, 'folder-plus': FolderPlus, 'git-branch': GitBranch,
    highlighter: Highlighter, info: Info, italic: Italic, keyboard: Keyboard, link: Link,
    list: List, 'list-ordered': ListOrdered, 'list-todo': ListTodo, lock: Lock,
    'maximize-2': Maximize2, 'minimize-2': Minimize2, minus: Minus, 'notebook-pen': NotebookPen,
    'panel-left': PanelLeft, pencil: Pencil, pin: Pin, 'pin-off': PinOff, plus: Plus, power: Power, 'refresh-cw': RefreshCw,
    regex: Regex, 'remove-formatting': RemoveFormatting, 'rotate-ccw': RotateCcw, 'rows-2': Rows2,
    search: Search, server: Server, settings: Settings, 'square-code': SquareCode,
    'square-chevron-right': SquareChevronRight, 'square-terminal': SquareTerminal, strikethrough: Strikethrough, terminal: Terminal,
    'text-align-center': TextAlignCenter, 'text-align-end': TextAlignEnd,
    'text-align-justify': TextAlignJustify, 'text-align-start': TextAlignStart,
    'text-quote': TextQuote, 'text-select': TextSelect, 'trash-2': Trash2,
    'triangle-alert': TriangleAlert, underline: Underline, upload: Upload, x: X, zap: Zap
};

const SVG_NS = 'http://www.w3.org/2000/svg';

function svgElement(tag, attrs) {
    const el = document.createElementNS(SVG_NS, tag);
    Object.entries(attrs).forEach(([key, value]) => el.setAttribute(key, value));
    return el;
}

// icon returns an <svg> that takes the color of the surrounding text.
export function icon(name, size = 16) {
    const svg = svgElement('svg', {
        class: 'icon', width: size, height: size, viewBox: '0 0 24 24', fill: 'none',
        stroke: 'currentColor', 'stroke-width': 1.75, 'stroke-linecap': 'round',
        'stroke-linejoin': 'round', 'aria-hidden': 'true'
    });
    const nodes = ICONS[name];
    if (!nodes) console.warn(`[pmux] unknown icon: ${name}`);
    (nodes || []).forEach(([tag, attrs]) => svg.appendChild(svgElement(tag, attrs)));
    return svg;
}

// setIcon replaces the icon of an element, keeping its text.
export function setIcon(el, name, size) {
    const old = el.querySelector(':scope > .icon');
    const next = icon(name, size || Number(old?.getAttribute('width')) || 16);
    if (old) old.replaceWith(next);
    else el.prepend(next);
}

// setLabel names an icon-only control for the tooltip and for screen readers.
export function setLabel(el, label) {
    el.title = label;
    el.setAttribute('aria-label', label);
}

export function iconButton(name, label, className, size = 14) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = className;
    setLabel(btn, label);
    btn.appendChild(icon(name, size));
    return btn;
}

// hydrateIcons fills the elements of static HTML marked with data-icon (and an
// optional data-icon-size). An element without text is named by its title.
export function hydrateIcons(root = document) {
    root.querySelectorAll('[data-icon]').forEach(el => {
        setIcon(el, el.dataset.icon, Number(el.dataset.iconSize) || 16);
        if (!el.hasAttribute('aria-label') && !el.textContent.trim() && el.title) el.setAttribute('aria-label', el.title);
    });
}
