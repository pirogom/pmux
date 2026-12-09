// Shared application state
export const state = {
    serverPort: 4799,
    serverToken: '',
    activeSession: null,
    activePaneId: null,
    sessions: [],
    profiles: [],
    profileFolders: [],
    detectedPresets: [],
    activePanesMap: new Map(), // paneId -> { term, ws, element }
    currentGitPollInterval: 3,
    // Client-side view state: sessionId -> [paneId] of panes hidden from the
    // layout. Hiding a pane never touches its process or connection; it is
    // only skipped when rendering the split layout.
    hiddenPanes: {}
};

export function getActiveWorkDir() {
    if (!state.activePaneId) return '';
    const paneInfo = state.activePanesMap.get(state.activePaneId);
    return paneInfo ? paneInfo.workDir : '';
}
