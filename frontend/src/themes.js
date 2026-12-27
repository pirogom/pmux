// --- Terminal Color Themes ---

const ANSI = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white'];

// theme builds an xterm.js theme; colors holds the 8 normal and 8 bright ones.
function theme(name, background, foreground, cursor, colors, extra = {}) {
    const palette = Object.fromEntries(colors.split(' ').map((c, i) => {
        const base = ANSI[i % 8];
        return [i < 8 ? base : `bright${base[0].toUpperCase()}${base.slice(1)}`, `#${c}`];
    }));
    return { name, colors: { background, foreground, cursor, cursorAccent: background, ...palette, ...extra } };
}

const SOLARIZED = '002b36 dc322f 859900 b58900 268bd2 d33682 2aa198 eee8d5 073642 cb4b16 586e75 657b83 839496 6c71c4 93a1a1 fdf6e3';
// The default translucent white selection cannot be seen on a light background.
const LIGHT = { selectionBackground: '#9cc7f580' };

export const DEFAULT_THEME = 'pmux';

export const themes = {
    // Uses the standard palette of xterm.js.
    pmux: { name: 'pmux Dark', colors: { background: '#0d0e11', foreground: '#abb2bf', cursor: '#528bff' } },
    campbell: theme('Campbell', '#0c0c0c', '#cccccc', '#ffffff',
        '0c0c0c c50f1f 13a10e c19c00 0037da 881798 3a96dd cccccc 767676 e74856 16c60c f9f1a5 3b78ff b4009e 61d6d6 f2f2f2'),
    dracula: theme('Dracula', '#282a36', '#f8f8f2', '#f8f8f2',
        '21222c ff5555 50fa7b f1fa8c bd93f9 ff79c6 8be9fd f8f8f2 6272a4 ff6e6e 69ff94 ffffa5 d6acff ff92df a4ffff ffffff'),
    'one-half-dark': theme('One Half Dark', '#282c34', '#dcdfe4', '#a3b3cc',
        '282c34 e06c75 98c379 e5c07b 61afef c678dd 56b6c2 dcdfe4 5a6374 e06c75 98c379 e5c07b 61afef c678dd 56b6c2 dcdfe4'),
    'solarized-dark': theme('Solarized Dark', '#002b36', '#839496', '#ffffff', SOLARIZED),
    'one-half-light': theme('One Half Light', '#fafafa', '#383a42', '#4f525d',
        '383a42 e45649 50a14f c18301 0184bc a626a4 0997b3 fafafa 4f525d df6c75 98c379 e4c07a 61afef c577dd 56b5c1 ffffff', LIGHT),
    'solarized-light': theme('Solarized Light', '#fdf6e3', '#657b83', '#002b36', SOLARIZED, LIGHT)
};
