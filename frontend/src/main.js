import { state } from './state.js';
import { hydrateIcons } from './icons.js';
import { initUiEvents } from './ui.js';
import { connectGlobalEventsWS } from './events.js';
import { refreshConfigAndProfiles, initProfileEvents } from './profiles.js';
import { refreshSessions, initWorkspaceEvents } from './workspace.js';
import { initSshEvents } from './ssh.js';
import { initTodoEvents } from './todo.js';
import { initNoteEvents } from './note.js';
import { startGitPollTimer, initGitEvents } from './git.js';
import { initCommands } from './commands.js';
import { initKeybindings } from './keybindings.js';
import { initPalette } from './palette.js';
import { initSearch } from './search.js';
import { initSettings } from './settings.js';

// Initialization
let isAppInitialized = false;

window.addEventListener('DOMContentLoaded', async () => {
    hydrateIcons();
    initCommands();
    initKeybindings();
    initPalette();
    initSearch();
    initSettings();
    initUiEvents();
    initWorkspaceEvents();
    initProfileEvents();
    initSshEvents();
    initTodoEvents();
    initNoteEvents();
    initGitEvents();

    const initConfig = async () => {
        if (isAppInitialized) return;
        try {
            if (window.go && window.go.main && window.go.main.App) {
                state.serverPort = await window.go.main.App.GetServerPort();
                if (window.go.main.App.GetServerToken) {
                    state.serverToken = await window.go.main.App.GetServerToken();
                }
                state.detectedPresets = await window.go.main.App.GetDetectedProfiles();
                isAppInitialized = true;
            } else {
                // Browser/dev fallback: the token must be supplied explicitly.
                const params = new URLSearchParams(location.search);
                state.serverToken = params.get('token') || localStorage.getItem('pmux_server_token') || '';
                if (!state.serverToken) {
                    console.warn('[pmux] No daemon token: open this page with ?token=<~/.pmux/token> or set localStorage.pmux_server_token.');
                }
                isAppInitialized = true;
            }
        } catch (e) {
            console.warn('Wails bindings info:', e);
        }
        await refreshConfigAndProfiles();
        await refreshSessions();
        connectGlobalEventsWS();
    };

    await initConfig();

    // Retry once after 200ms only if Wails IPC bindings were not ready on initial load
    if (!isAppInitialized) {
        setTimeout(initConfig, 200);
    }

    // Initial Git Status poll timer (default 3 seconds, or the saved interval if already restored)
    startGitPollTimer(state.currentGitPollInterval);
});
