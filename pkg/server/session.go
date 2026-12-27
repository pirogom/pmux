package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"pmux/pkg/config"
	"pmux/pkg/conpty"
	"pmux/pkg/termlib"
)

// paneEnv returns the current process environment plus WT_SESSION, MSYS, CYGWIN, TERM, and COLORTERM markers.
// Windows Terminal injects WT_SESSION into shells it launches via ConPTY;
// MSYS2's -defterm runtime appears to use its presence to pick a console
// handling path that survives Ctrl+C without losing the ConPTY connection.
// In addition, MSYS=enable_pcon and CYGWIN=enable_pcon ensure MSYS2/Cygwin tools
// (such as MSYS2's OpenSSH /usr/bin/ssh) use ConPTY natively rather than attempting
// to allocate named pipe POSIX pseudo-terminals that hang without terminal output.
// TERM=xterm-256color ensures full-featured ANSI sequence negotiation for ssh, vim, etc.
func paneEnv() []string {
	// Never leak daemon credentials into the shells (and therefore into every
	// program the user runs inside pmux).
	raw := os.Environ()
	env := make([]string, 0, len(raw)+5)
	for _, kv := range raw {
		if strings.HasPrefix(strings.ToUpper(kv), "PMUX_TOKEN=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "WT_SESSION="+uuid.NewString())

	var hasMsys, hasCygwin, hasTerm, hasColorTerm bool
	for _, kv := range env {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "MSYS=") {
			hasMsys = true
		} else if strings.HasPrefix(upper, "CYGWIN=") {
			hasCygwin = true
		} else if strings.HasPrefix(upper, "TERM=") {
			hasTerm = true
		} else if strings.HasPrefix(upper, "COLORTERM=") {
			hasColorTerm = true
		}
	}
	if !hasMsys {
		env = append(env, "MSYS=enable_pcon")
	}
	if !hasCygwin {
		env = append(env, "CYGWIN=enable_pcon")
	}
	if !hasTerm {
		env = append(env, "TERM=xterm-256color")
	}
	if !hasColorTerm {
		env = append(env, "COLORTERM=truecolor")
	}
	return env
}

type SplitDirection string

const (
	// SplitHorizontal stacks panes vertically (top/bottom).
	SplitHorizontal SplitDirection = "horizontal"
	// SplitVertical places panes side by side (left/right).
	SplitVertical SplitDirection = "vertical"
)

type LayoutNode struct {
	ID        string         `json:"id"`        // Pane ID (Leaf 노드일 때)
	Direction SplitDirection `json:"direction"` // 분할 방향 (Parent 노드일 때)
	Ratio     float64        `json:"ratio"`     // 분할 비율 (0.5 기본)
	Children  []*LayoutNode  `json:"children"`  // 자식 노드
}

// clientView tracks a single attached client's viewport geometry for a pane.
// The pane keeps ONE canonical terminal size (the largest attached client,
// mirroring tmux's `window-size largest`), so each client only reports its
// own viewport size and the underlying ConPTY is resized only when the
// canonical size itself changes.
// outMsg is a frame for a client: terminal output, or a JSON control message.
type outMsg struct {
	data    []byte
	control bool
}

type clientView struct {
	conn *websocket.Conn
	ch   chan outMsg
	cols int
	rows int
}

type Pane struct {
	ID        string                          `json:"id"`
	SessionID string                          `json:"sessionId"`
	WorkDir   string                          `json:"workDir"`
	Command   string                          `json:"command"`
	Args      []string                        `json:"args"`
	Cols      int                             `json:"cols"`
	Rows      int                             `json:"rows"`
	PTY       *conpty.ConPTY                  `json:"-"`
	Clients   map[*websocket.Conn]*clientView `json:"-"`
	// profileEnv holds the profile-specific environment overrides, reused when
	// splitting so child panes behave the same without sharing WT_SESSION.
	profileEnv []string
	// saved holds the launch parameters from the profile when the pane had to
	// be restored with fallback ones, so persisting does not overwrite them.
	saved       *launchSpec
	resizeTimer *time.Timer
	inCh        chan []byte
	inDone      chan struct{}
	inOnce      sync.Once
	// overflow holds input chunks that did not fit into inCh. It is bounded so
	// a flood of paste data can never spawn unbounded goroutines or grow
	// memory without limit.
	overflowMu sync.Mutex
	overflow   [][]byte
	// screen/parser maintain a shadow terminal screen model (tmux-style) fed by
	// the pane's ConPTY output stream. Reconnecting clients are resynchronised
	// from this parsed state (scrollback + visible screen) rather than by
	// replaying raw bytes, which diverges from the live screen for incremental
	// TUI updates. The parser also maintains the active VT private-mode state
	// used to resynchronise clients (renderResync). screenMu serialises
	// model access between the read loop (writer) and client attach/resize
	// (readers). Lock order: pane.mu -> screenMu.
	screen   *termlib.Screen
	parser   *termlib.Parser
	screenMu sync.Mutex
	// onExit is invoked when the read loop ends. keepProcessAlive is true when
	// the ConPTY output pipe closed (EOF) while the root process was still
	// STILL_ACTIVE — an anomaly (observed with MSYS2 -defterm shells) rather
	// than a genuine process exit, so the still-running process must not be
	// force-killed.
	onExit func(sessionID, paneID string, keepProcessAlive bool)
	// onActivity reports output (or a bell) so clients can mark tabs that are
	// not on screen. Set before the read loop starts.
	onActivity func(bell bool)
	// quietUntil suppresses output activity caused by startup banners and by
	// the repaints that follow a resize; lastActivity throttles reports.
	quietUntil   time.Time
	lastActivity time.Time
	lastBell     time.Time
	mu           sync.Mutex
}

const (
	startupQuiet     = 3 * time.Second
	redrawQuiet      = 1500 * time.Millisecond
	activityThrottle = time.Second
)

// activityDue decides whether a chunk of output is worth reporting. A bell is
// reported even during quiet periods, which only repaints cause. Must be called
// with p.mu held.
func (p *Pane) activityDue(bell bool, now time.Time) bool {
	if bell {
		if now.Sub(p.lastBell) < activityThrottle {
			return false
		}
		p.lastBell = now
		return true
	}
	if now.Before(p.quietUntil) || now.Sub(p.lastActivity) < activityThrottle {
		return false
	}
	p.lastActivity = now
	return true
}

// maxPaneInputOverflow bounds the per-pane overflow queue (chunks).
const maxPaneInputOverflow = 1024

func newPane(paneID, sessionID, workDir, command string, args []string, cols, rows int, ptyInst *conpty.ConPTY, onExit func(sID, pID string, keepProcessAlive bool)) *Pane {
	screen := termlib.NewScreen(cols, rows)
	p := &Pane{
		quietUntil: time.Now().Add(startupQuiet),
		ID:         paneID,
		SessionID:  sessionID,
		WorkDir:    workDir,
		Command:    command,
		Args:       args,
		Cols:       cols,
		Rows:       rows,
		PTY:        ptyInst,
		Clients:    make(map[*websocket.Conn]*clientView),
		inCh:       make(chan []byte, 1024),
		inDone:     make(chan struct{}),
		screen:     screen,
		parser:     termlib.NewParser(screen),
		onExit:     onExit,
	}
	go p.inputLoop()
	return p
}

// feedScreen parses an output chunk into the shadow screen model and reports
// whether it rang the bell. Called from the pane read loop for every ConPTY
// output chunk.
func (p *Pane) feedScreen(chunk []byte) (bell bool) {
	p.screenMu.Lock()
	defer p.screenMu.Unlock()
	if p.parser == nil {
		return false
	}
	before := p.parser.Bells()
	_, _ = p.parser.Write(chunk)
	return p.parser.Bells() != before
}

// renderResync returns the byte stream a reconnecting client writes to a freshly
// reset terminal to reconstruct the pane: scrollback history followed by the
// visible screen, with all modes. Returns nil when the model has not been
// initialised.
func (p *Pane) renderResync() []byte {
	p.screenMu.Lock()
	defer p.screenMu.Unlock()
	if p.parser == nil {
		return nil
	}
	return p.parser.Resync()
}

// resizeScreen keeps the shadow screen model in step with the pane's canonical
// terminal size. It returns the output that corrects the clients' cursor.
func (p *Pane) resizeScreen(cols, rows int) []byte {
	p.screenMu.Lock()
	defer p.screenMu.Unlock()
	if p.screen != nil && p.screen.Resize(cols, rows) {
		return p.parser.ResizeSequence()
	}
	return nil
}

// broadcast queues output for every client. It must be called with p.mu held,
// and returns the clients that are too far behind.
func (p *Pane) broadcast(output []byte) (overflowed []*websocket.Conn) {
	for _, cv := range p.Clients {
		select {
		case cv.ch <- outMsg{data: output}:
		default:
			overflowed = append(overflowed, cv.conn)
		}
	}
	return overflowed
}

// setHistory limits the scrollback of the screen model; 0 is the default.
func (p *Pane) setHistory(lines int) {
	if lines == 0 {
		lines = termlib.DefaultHistory
	}
	p.screenMu.Lock()
	defer p.screenMu.Unlock()
	if p.screen != nil {
		p.screen.SetHistory(lines)
	}
}

// clearScrollback drops the history of the screen model and of every client.
// The ConPTY host keeps none.
func (p *Pane) clearScrollback() {
	p.mu.Lock()
	p.screenMu.Lock()
	var seq []byte
	if p.parser != nil {
		seq = p.parser.ClearHistory()
	}
	p.screenMu.Unlock()
	var overflowed []*websocket.Conn
	if seq != nil {
		overflowed = p.broadcast(seq)
	}
	p.mu.Unlock()
	closeOverflowed(overflowed)
}

// WriteInput queues terminal input for the pane. Ordering is preserved: once
// the bounded channel is full, further chunks are appended to an overflow
// queue (also bounded) instead of spawning a goroutine per chunk.
func (p *Pane) WriteInput(data []byte) {
	if len(data) == 0 {
		return
	}
	chunk := make([]byte, len(data))
	copy(chunk, data)

	p.overflowMu.Lock()
	hasOverflow := len(p.overflow) > 0
	if hasOverflow {
		if len(p.overflow) < maxPaneInputOverflow {
			p.overflow = append(p.overflow, chunk)
			p.overflowMu.Unlock()
			return
		}
		p.overflowMu.Unlock()
		return // drop rather than grow without bound
	}
	p.overflowMu.Unlock()

	select {
	case <-p.inDone:
		return
	case p.inCh <- chunk:
	default:
		p.overflowMu.Lock()
		if len(p.overflow) < maxPaneInputOverflow {
			p.overflow = append(p.overflow, chunk)
		}
		p.overflowMu.Unlock()
	}
}

// popOverflow removes and returns the oldest overflow chunk, or nil.
func (p *Pane) popOverflow() []byte {
	p.overflowMu.Lock()
	defer p.overflowMu.Unlock()
	if len(p.overflow) == 0 {
		return nil
	}
	chunk := p.overflow[0]
	p.overflow[0] = nil
	p.overflow = p.overflow[1:]
	return chunk
}

func (p *Pane) inputLoop() {
	write := func(data []byte) {
		p.mu.Lock()
		ptyInst := p.PTY
		p.mu.Unlock()
		if ptyInst != nil && ptyInst.InPipe != nil {
			_, _ = ptyInst.InPipe.Write(data)
		}
	}
	for {
		select {
		case <-p.inDone:
			return
		case data, ok := <-p.inCh:
			if !ok {
				return
			}
			write(data)
			// Drain anything that was queued while the channel was full.
			for {
				next := p.popOverflow()
				if next == nil {
					break
				}
				write(next)
			}
		}
	}
}

func (p *Pane) CloseInput() {
	p.inOnce.Do(func() {
		close(p.inDone)
	})
}

// resyncClient queues a full resync, behind the output already queued for that
// client. It makes a manual refresh authoritative: ConPTY repaints nothing for a
// plain shell screen.
func (p *Pane) resyncClient(conn *websocket.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cv := p.Clients[conn]; cv != nil {
		select {
		case cv.ch <- outMsg{data: append([]byte("\x1bc"), p.renderResync()...)}:
		default: // the next output chunk disconnects a client this far behind
		}
	}
}

// TriggerForceRedraw records the given size and schedules a full ConPTY
// redraw at it (no duplicate check — callers own change detection).
func (p *Pane) TriggerForceRedraw(cols, rows int) {
	if cols < 10 || rows < 3 {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.Cols = cols
	p.Rows = rows
	p.quietUntil = time.Now().Add(redrawQuiet)
	if p.resizeTimer != nil {
		p.resizeTimer.Stop()
	}

	p.resizeTimer = time.AfterFunc(35*time.Millisecond, func() {
		p.mu.Lock()
		c := p.Cols
		r := p.Rows
		ptyInst := p.PTY
		p.mu.Unlock()

		if ptyInst != nil && c >= 10 && r >= 3 {
			go func(inst *conpty.ConPTY, targetCols, targetRows int) {
				_ = inst.ForceRedraw(targetCols, targetRows)
			}(ptyInst, c, r)
		}
	})
}

// scheduleConptyResize debounces an actual ConPTY resize to the pane's
// current canonical size. Unlike TriggerResize it performs no duplicate
// check: the caller has already committed p.Cols/p.Rows, so comparing them
// again would skip the real resize entirely.
func (p *Pane) scheduleConptyResize() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.quietUntil = time.Now().Add(redrawQuiet)
	if p.resizeTimer != nil {
		p.resizeTimer.Stop()
	}

	p.resizeTimer = time.AfterFunc(30*time.Millisecond, func() {
		p.mu.Lock()
		c := p.Cols
		r := p.Rows
		ptyInst := p.PTY
		p.mu.Unlock()

		if ptyInst != nil && c >= 10 && r >= 3 {
			// Asynchronous non-blocking Win32 API invocation
			go func(inst *conpty.ConPTY, targetCols, targetRows int) {
				_ = inst.Resize(targetCols, targetRows)
			}(ptyInst, c, r)
		}
	})
}

// canonicalSize returns the pane's canonical terminal size: the largest
// dimensions reported by any attached client (tmux `window-size largest`
// behavior). Clients that have not reported a viewport yet (0x0) are ignored
// so they cannot collapse the canonical size; when no client has a valid
// viewport the pane's current size is kept. Must be called with p.mu held.
func (p *Pane) canonicalSize() (cols, rows int) {
	hasView := false
	for _, cv := range p.Clients {
		if cv.cols < 10 || cv.rows < 3 {
			continue // viewport not reported yet — leave the size untouched
		}
		hasView = true
		if cv.cols > cols {
			cols = cv.cols
		}
		if cv.rows > rows {
			rows = cv.rows
		}
	}
	if !hasView {
		return p.Cols, p.Rows
	}
	return cols, rows
}

// queuePaneSize notifies all attached clients of the pane's canonical
// terminal size, followed by cursor. It must be called with p.mu held: the
// message has to take the same place in every client's stream as the resize has
// in the shadow screen's, or they wrap output differently. It returns the
// clients that are too far behind. Each client sizes its terminal buffer to this size; clients
// whose viewport is smaller display a clipped viewport into the canonical
// screen (tmux-style), so the raw byte stream stays identical for everyone.
func (p *Pane) queuePaneSize(cols, rows int, cursor []byte) (overflowed []*websocket.Conn) {
	msg, err := json.Marshal(map[string]interface{}{
		"type": "pane-size",
		"cols": cols,
		"rows": rows,
	})
	if err != nil {
		return nil
	}
	for _, cv := range p.Clients {
		select {
		case cv.ch <- outMsg{data: msg, control: true}:
		default:
			overflowed = append(overflowed, cv.conn)
			continue
		}
		if len(cursor) > 0 {
			select {
			case cv.ch <- outMsg{data: cursor}:
			default: // the next output chunk disconnects a client this far behind
			}
		}
	}
	return overflowed
}

// HandleClientResize records a single client's viewport size and resizes the
// pane's ConPTY only when the canonical (largest) size changes. Clients
// resizing within the canonical size never trigger a terminal redraw — the
// core fix for multi-client sessions with different window sizes.
// It returns the pane's current canonical size.
func (sm *SessionManager) HandleClientResize(paneID string, conn *websocket.Conn, cols, rows int) (int, int) {
	if cols < 10 || rows < 3 {
		return 0, 0 // Ignore invalid/tiny bounds, mirroring TriggerResize
	}
	pane, ok := sm.GetPane(paneID)
	if !ok {
		return 0, 0
	}

	pane.mu.Lock()
	cv, ok := pane.Clients[conn]
	if !ok {
		// Unknown client (e.g. stale message after detach): report the
		// current canonical size without touching the ConPTY.
		curCols, curRows := pane.Cols, pane.Rows
		pane.mu.Unlock()
		return curCols, curRows
	}
	cv.cols = cols
	cv.rows = rows
	return pane.commitCanonicalSize()
}

// HandleClientHidden records that a client keeps its connection but no longer
// shows the pane (another tab or session, hidden, zoomed away), so its viewport
// stops counting toward the canonical size.
func (sm *SessionManager) HandleClientHidden(paneID string, conn *websocket.Conn) {
	pane, ok := sm.GetPane(paneID)
	if !ok {
		return
	}
	pane.mu.Lock()
	cv, ok := pane.Clients[conn]
	if !ok {
		pane.mu.Unlock()
		return
	}
	cv.cols, cv.rows = 0, 0
	pane.commitCanonicalSize()
}

// commitCanonicalSize applies the size derived from the attached viewports.
// It must be called with p.mu held and releases it.
func (p *Pane) commitCanonicalSize() (cols, rows int) {
	cols, rows = p.canonicalSize()
	changed := cols != p.Cols || rows != p.Rows
	var overflowed []*websocket.Conn
	if changed {
		p.Cols = cols
		p.Rows = rows
		// Resize the shadow screen in the same lock hold that commits the
		// canonical size (lock order pane.mu -> screenMu), so no output
		// chunk can be parsed against the old dimensions once the size has
		// changed.
		overflowed = p.queuePaneSize(cols, rows, p.resizeScreen(cols, rows))
	}
	p.mu.Unlock()

	if changed {
		p.scheduleConptyResize()
	}
	closeOverflowed(overflowed)
	return cols, rows
}

// HandleClientDetach removes a client from the pane and recomputes the
// canonical size. When the largest client leaves, the pane is shrunk to the
// next largest attached client and all remaining clients are notified.
func (sm *SessionManager) HandleClientDetach(paneID string, conn *websocket.Conn) {
	pane, ok := sm.GetPane(paneID)
	if !ok {
		return
	}

	pane.mu.Lock()
	cv, ok := pane.Clients[conn]
	if !ok {
		pane.mu.Unlock()
		return
	}
	delete(pane.Clients, conn)
	close(cv.ch)
	pane.commitCanonicalSize()
}

// Tab is one screen of a session with its own split layout. Which tab a client
// is looking at is client-side state and deliberately not tracked here.
type Tab struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"` // empty: clients show "Tab N"
	Layout       *LayoutNode `json:"layout"`
	ActivePaneID string      `json:"activePaneId"`
}

// launchSpec is what a pane runs and where.
type launchSpec struct {
	command string
	args    []string
	workDir string
}

type Session struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	ProfileID string    `json:"profileId"`
	CreatedAt time.Time `json:"createdAt"`
	// Panes holds the panes of every tab.
	Panes map[string]*Pane `json:"panes"`
	Tabs  []*Tab           `json:"tabs"`
	// Warning tells the creating client that the saved layout was not restored
	// as saved.
	Warning string `json:"warning,omitempty"`
	mu      sync.RWMutex
	// noPersist protects the saved layout of a profile that could not be
	// restored from being replaced by this session's stand-in layout.
	noPersist bool
	// layoutSeq orders concurrent layout snapshots so an older snapshot can
	// never overwrite a newer one on disk.
	layoutSeq atomic.Uint64
	persistMu sync.Mutex
}

type EventBroadcaster func(eventType string, data interface{})

type SessionManager struct {
	sessions    map[string]*Session
	panes       map[string]*Pane
	broadcaster EventBroadcaster
	orphans     *OrphanTracker
	mu          sync.RWMutex
	scrollback  atomic.Int32 // lines of history per pane, 0 = default
}

// SetScrollback changes how many lines of history the panes keep.
func (sm *SessionManager) SetScrollback(lines int) {
	sm.scrollback.Store(int32(lines))
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	for _, p := range sm.panes {
		p.setHistory(lines)
	}
}

func NewSessionManager() *SessionManager {
	return &SessionManager{
		sessions: make(map[string]*Session),
		panes:    make(map[string]*Pane),
		orphans:  NewOrphanTracker(),
	}
}

// ShutdownOrphans terminates any processes left running by the
// forceKill=false path in closePaneInternal, ignoring their grace period.
// Call before the pmux server process exits.
func (sm *SessionManager) ShutdownOrphans() {
	sm.orphans.Shutdown()
}

func (sm *SessionManager) SetBroadcaster(b EventBroadcaster) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.broadcaster = b
}

func (sm *SessionManager) notifyChange(eventType string, data interface{}) {
	if sm.broadcaster != nil {
		go sm.broadcaster(eventType, data)
	}
}

func (sm *SessionManager) CreateSession(profileID, name, command string, args []string, workDir string, cols, rows int) (*Session, *Pane, error) {
	sessionID := "sess_" + uuid.NewString()

	if name == "" {
		sm.mu.RLock()
		name = fmt.Sprintf("Session %d", len(sm.sessions)+1)
		sm.mu.RUnlock()
	}

	// 1. Resolve the profile (strictly by ID — the previous name-prefix
	// heuristic could attach a session to the wrong profile).
	var savedTabs []*config.SavedTab
	var matchedProfileID string
	var profileEnv []string
	if profileID != "" {
		if cfg, err := config.LoadConfig(); err == nil && cfg != nil {
			for _, prof := range cfg.Profiles {
				if prof.ID == profileID {
					matchedProfileID = prof.ID
					savedTabs = savedTabsOf(prof)
					profileEnv = prof.Env
					break
				}
			}
		}
	}
	env := append(paneEnv(), profileEnv...)

	// 2. If saved tabs exist, reconstruct them. ConPTY creation happens
	// outside the manager lock so a slow shell startup does not block every
	// other session API call.
	restoreFailed := false
	if needsRestore(savedTabs) {
		fallback := launchSpec{command: command, args: args, workDir: workDir}
		tabs, panes, errBuild := sm.buildTabsFromSaved(savedTabs, sessionID, cols, rows, profileEnv, fallback)
		if errBuild == nil && len(tabs) > 0 {
			sess := &Session{
				ID:        sessionID,
				Name:      name,
				ProfileID: matchedProfileID,
				CreatedAt: time.Now(),
				Panes:     panes,
				Tabs:      tabs,
			}
			for _, p := range panes {
				if p.saved != nil {
					sess.Warning = "Some panes could not start as saved (missing folder or program?) and use the profile's settings. The saved layout is kept."
				}
			}
			firstPane := panes[tabs[0].ActivePaneID]

			for _, p := range panes {
				p.profileEnv = profileEnv
			}
			sm.mu.Lock()
			sm.sessions[sessionID] = sess
			for id, p := range panes {
				sm.panes[id] = p
			}
			sm.mu.Unlock()

			for _, p := range panes {
				sm.startPane(p)
			}
			sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": "created"})
			return sess, firstPane, nil
		}
		restoreFailed = true
		log.Printf("[session persistence] restore failed for profile %s: %v", matchedProfileID, errBuild)
		// Partial failure: make sure no half-built PTY is leaked.
		for _, p := range panes {
			if p.PTY != nil {
				p.PTY.Close()
			}
			p.CloseInput()
		}
	}

	// 3. Default single-pane creation
	paneID := "pane_" + uuid.NewString()
	ptyInst, err := conpty.New(command, launchArgs(command, args), workDir, env, cols, rows)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create ConPTY: %w", err)
	}

	pane := newPane(paneID, sessionID, workDir, command, args, cols, rows, ptyInst, func(sID, pID string, keepProcessAlive bool) {
		_ = sm.closePaneInternal(sID, pID, !keepProcessAlive)
	})
	pane.setHistory(int(sm.scrollback.Load()))
	pane.profileEnv = profileEnv

	sess := &Session{
		ID:        sessionID,
		Name:      name,
		ProfileID: matchedProfileID,
		CreatedAt: time.Now(),
		Panes:     map[string]*Pane{paneID: pane},
		Tabs:      []*Tab{newTab(loneTabName(savedTabs), paneID)},
	}
	if restoreFailed {
		sess.noPersist = true
		sess.Warning = "The saved layout could not be restored. Changes in this session will not overwrite it."
	}

	sm.mu.Lock()
	sm.sessions[sessionID] = sess
	sm.panes[paneID] = pane
	sm.mu.Unlock()

	sm.startPane(pane)

	sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": "created"})
	return sess, pane, nil
}

// savedTabsOf returns a profile's persisted tabs, reading a layout saved by a
// version without tabs as a single tab.
func savedTabsOf(prof config.Profile) []*config.SavedTab {
	if len(prof.SavedTabs) > 0 {
		return prof.SavedTabs
	}
	if prof.SavedLayout != nil {
		return []*config.SavedTab{{Layout: prof.SavedLayout}}
	}
	return nil
}

// needsRestore reports whether the saved tabs describe more than the default
// session. A lone single-pane tab is created from the profile's current
// command and folder, so that editing the profile takes effect.
func needsRestore(tabs []*config.SavedTab) bool {
	if len(tabs) != 1 {
		return len(tabs) > 1
	}
	return tabs[0] != nil && tabs[0].Layout != nil && len(tabs[0].Layout.Children) > 0
}

// loneTabName is the name a default session's only tab was saved with.
func loneTabName(tabs []*config.SavedTab) string {
	if len(tabs) == 1 && tabs[0] != nil && !needsRestore(tabs) {
		return tabs[0].Name
	}
	return ""
}

// buildTabsFromSaved materializes saved tabs into live panes. It does not touch
// SessionManager state so it can run without holding sm.mu. The returned panes
// include those created before a failure, so the caller can release them.
func (sm *SessionManager) buildTabsFromSaved(saved []*config.SavedTab, sessionID string, cols, rows int, profileEnv []string, fallback launchSpec) ([]*Tab, map[string]*Pane, error) {
	panes := make(map[string]*Pane)
	var tabs []*Tab
	for _, st := range saved {
		if st == nil {
			continue
		}
		layout, firstPane, err := sm.buildLayoutNode(st.Layout, sessionID, panes, cols, rows, profileEnv, fallback)
		if err != nil {
			return nil, panes, err
		}
		if layout == nil || firstPane == nil {
			continue
		}
		tab := newTab(st.Name, firstPane.ID)
		tab.Layout = layout
		tabs = append(tabs, tab)
	}
	return tabs, panes, nil
}

// startSaved starts a saved pane. A folder or program that has since gone
// away must not discard the whole layout, so it falls back step by step to the
// profile's own settings and reports what was actually launched.
func startSaved(saved, fallback launchSpec, profileEnv []string, cols, rows int) (*conpty.ConPTY, launchSpec, error) {
	candidates := []launchSpec{
		saved,
		{saved.command, saved.args, fallback.workDir},
		{fallback.command, fallback.args, fallback.workDir},
		{fallback.command, fallback.args, ""},
	}
	var firstErr error
	for _, c := range candidates {
		if c.command == "" {
			continue
		}
		// Every pane gets its own WT_SESSION marker, matching a fresh split.
		env := append(paneEnv(), profileEnv...)
		ptyInst, err := conpty.New(c.command, launchArgs(c.command, c.args), c.workDir, env, cols, rows)
		if err == nil {
			return ptyInst, c, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, saved, firstErr
}

func (sm *SessionManager) buildLayoutNode(node *config.SavedLayoutNode, sessionID string, panes map[string]*Pane, cols, rows int, profileEnv []string, fallback launchSpec) (*LayoutNode, *Pane, error) {
	if node == nil {
		return nil, nil, nil
	}

	if len(node.Children) == 0 {
		paneID := "pane_" + uuid.NewString()

		cmd := node.Command
		if cmd == "" {
			cmd = "cmd.exe"
		}

		saved := launchSpec{command: cmd, args: node.Args, workDir: node.WorkDir}
		ptyInst, used, err := startSaved(saved, fallback, profileEnv, cols, rows)
		if err != nil {
			return nil, nil, err
		}

		pane := newPane(paneID, sessionID, used.workDir, used.command, used.args, cols, rows, ptyInst, func(sID, pID string, keepProcessAlive bool) {
			_ = sm.closePaneInternal(sID, pID, !keepProcessAlive)
		})
		pane.setHistory(int(sm.scrollback.Load()))
		if used.command != saved.command || used.workDir != saved.workDir {
			pane.saved = &saved
		}
		panes[paneID] = pane

		return &LayoutNode{ID: paneID, Ratio: node.Ratio}, pane, nil
	}

	var childNodes []*LayoutNode
	var firstPane *Pane

	for _, childSaved := range node.Children {
		childLayout, paneInst, err := sm.buildLayoutNode(childSaved, sessionID, panes, cols, rows, profileEnv, fallback)
		if err != nil {
			return nil, nil, err
		}
		if childLayout != nil {
			childNodes = append(childNodes, childLayout)
			if firstPane == nil && paneInst != nil {
				firstPane = paneInst
			}
		}
	}

	ratio := node.Ratio
	if ratio <= 0 {
		ratio = 0.5
	}

	return &LayoutNode{
		Direction: SplitDirection(node.Direction),
		Ratio:     ratio,
		Children:  childNodes,
	}, firstPane, nil
}

// startPane begins streaming a registered pane's output.
func (sm *SessionManager) startPane(p *Pane) {
	p.onActivity = func(bell bool) {
		sm.notifyChange("pane_activity", map[string]interface{}{"sessionId": p.SessionID, "paneId": p.ID, "bell": bell})
	}
	go p.readLoop()
}

func (sm *SessionManager) RenameSession(sessionID, newName string) error {
	sm.mu.Lock()
	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		return fmt.Errorf("session not found: %s", sessionID)
	}
	newName = strings.TrimSpace(newName)
	if newName == "" {
		sm.mu.Unlock()
		return fmt.Errorf("session name cannot be empty")
	}
	runes := []rune(newName)
	if len(runes) > 256 {
		newName = string(runes[:256])
	}
	sess.Name = newName
	sm.mu.Unlock()

	sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": "renamed"})
	return nil
}

// spawnPaneFrom starts a new pane that inherits the source pane's launch
// parameters for every argument left empty. The pane is not registered and its
// read loop is not started; the caller does both (or discards it).
func (sm *SessionManager) spawnPaneFrom(sessionID, sourcePaneID, idPrefix, command string, args []string, workDir string, cols, rows int) (*Pane, error) {
	// Read the source's launch parameters under a short read lock, then create
	// the ConPTY without holding the manager lock.
	sm.mu.RLock()
	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.RUnlock()
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	source, ok := sess.Panes[sourcePaneID]
	if !ok {
		sm.mu.RUnlock()
		return nil, fmt.Errorf("parent pane not found: %s", sourcePaneID)
	}
	if command == "" {
		command = source.Command
		args = source.Args
	}
	if workDir == "" {
		workDir = source.WorkDir
	}
	profileEnv := source.profileEnv
	sm.mu.RUnlock()
	env := append(paneEnv(), profileEnv...)

	paneID := idPrefix + uuid.NewString()

	ptyInst, err := conpty.New(command, launchArgs(command, args), workDir, env, cols, rows)
	if err != nil {
		return nil, fmt.Errorf("failed to create ConPTY: %w", err)
	}

	pane := newPane(paneID, sessionID, workDir, command, args, cols, rows, ptyInst, func(sID, pID string, keepProcessAlive bool) {
		_ = sm.closePaneInternal(sID, pID, !keepProcessAlive)
	})
	pane.setHistory(int(sm.scrollback.Load()))
	pane.profileEnv = profileEnv
	return pane, nil
}

// discard releases a spawned pane that was never registered.
func (p *Pane) discard() {
	p.PTY.Close()
	p.CloseInput()
}

func (sm *SessionManager) SplitPane(sessionID, parentPaneID string, direction SplitDirection, command string, args []string, workDir string, cols, rows int) (*Pane, error) {
	pane, err := sm.spawnPaneFrom(sessionID, parentPaneID, "pane_split_", command, args, workDir, cols, rows)
	if err != nil {
		return nil, err
	}

	sm.mu.Lock()
	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		pane.discard()
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	tab := findTabByPane(sess, parentPaneID)
	if tab == nil {
		sm.mu.Unlock()
		pane.discard()
		return nil, fmt.Errorf("parent pane not found: %s", parentPaneID)
	}

	sess.Panes[pane.ID] = pane
	sm.panes[pane.ID] = pane
	tab.ActivePaneID = pane.ID

	// Update Layout Tree
	tab.Layout = insertLayoutNode(tab.Layout, parentPaneID, pane.ID, direction)

	snapshot, seq := persistLayoutLocked(sess)
	sm.mu.Unlock()

	sm.startPane(pane)

	// Persist layout changes outside the lock (config I/O must not block the
	// session API).
	saveLayoutSnapshot(sess, snapshot, seq)
	sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": "split"})

	return pane, nil
}

func insertLayoutNode(current *LayoutNode, parentID, newID string, dir SplitDirection) *LayoutNode {
	if current == nil {
		return &LayoutNode{ID: newID}
	}
	if current.ID == parentID {
		// Split this leaf node: inherit target node's ratio for the new parent branch node
		inheritedRatio := current.Ratio
		if inheritedRatio <= 0 {
			inheritedRatio = 1.0
		}
		return &LayoutNode{
			Direction: dir,
			Ratio:     inheritedRatio,
			Children: []*LayoutNode{
				{ID: parentID, Ratio: 0},
				{ID: newID, Ratio: 0},
			},
		}
	}
	for i, child := range current.Children {
		current.Children[i] = insertLayoutNode(child, parentID, newID, dir)
	}
	return current
}

// SwapPanePositions exchanges the layout positions of two panes within a
// session. The panes themselves (processes, PTYs, client connections) are
// untouched — only their places in the layout tree are swapped, so each pane
// appears where the other one was.
func (sm *SessionManager) SwapPanePositions(sessionID, paneID, targetPaneID string) error {
	sm.mu.Lock()
	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		return fmt.Errorf("session not found: %s", sessionID)
	}
	if _, ok := sess.Panes[paneID]; !ok {
		sm.mu.Unlock()
		return fmt.Errorf("pane not found: %s", paneID)
	}
	if _, ok := sess.Panes[targetPaneID]; !ok {
		sm.mu.Unlock()
		return fmt.Errorf("target pane not found: %s", targetPaneID)
	}
	tab := findTabByPane(sess, paneID)
	if tab == nil || !swapLayoutLeafIDs(tab.Layout, paneID, targetPaneID) {
		sm.mu.Unlock()
		return fmt.Errorf("panes not found in the same tab layout: %s / %s", paneID, targetPaneID)
	}
	layoutSnapshot, layoutSeq := persistLayoutLocked(sess)
	sm.mu.Unlock()

	// Persist layout changes outside the lock (config I/O must not block the
	// session API).
	saveLayoutSnapshot(sess, layoutSnapshot, layoutSeq)
	sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": "swap-pane"})
	return nil
}

// swapLayoutLeafIDs exchanges the IDs of the two leaf nodes carrying the given
// pane IDs, effectively swapping their positions in the layout tree. It
// returns false when either ID is not present, leaving the tree untouched.
func swapLayoutLeafIDs(node *LayoutNode, idA, idB string) bool {
	if node == nil || idA == "" || idB == "" || idA == idB {
		return false
	}
	var nodeA, nodeB *LayoutNode
	var find func(n *LayoutNode)
	find = func(n *LayoutNode) {
		if n == nil {
			return
		}
		if n.ID == idA && nodeA == nil {
			nodeA = n
		} else if n.ID == idB && nodeB == nil {
			nodeB = n
		}
		for _, child := range n.Children {
			find(child)
		}
	}
	find(node)
	if nodeA == nil || nodeB == nil {
		return false
	}
	nodeA.ID, nodeB.ID = idB, idA
	return true
}

// stillActiveExitCode is the Win32 STILL_ACTIVE sentinel returned by
// GetExitCodeProcess for a process that has not exited yet.
const stillActiveExitCode = 259

func (p *Pane) readLoop() {
	log.Printf("[conpty server] Starting read loop for pane %s (PID: %d)", p.ID, p.PTY.Pid)
	buf := make([]byte, 65536) // 64KB buffer for fast ANSI sequence draining
	stillActive := false
	for {
		n, err := p.PTY.OutPipe.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])

			p.mu.Lock()
			// Feed the shadow screen model and broadcast the chunk atomically
			// under pane.mu. handleWSPane registers a new client and snapshots
			// the resync under the same lock, so a chunk can never be BOTH
			// captured by a resync snapshot AND queued as live output to that
			// client — which would deliver it twice and ghost freshly created
			// panes whose shell is still emitting startup output. The parser
			// also maintains the modes that belong to the resync.
			bell := p.feedScreen(chunk)
			notify := p.onActivity != nil && p.activityDue(bell, time.Now())

			// Non-blocking broadcast to all active client channels. A
			// client that cannot keep up is disconnected instead of having
			// output silently dropped: on reconnect the client is
			// resynchronised from the shadow screen model (scrollback +
			// visible screen), not by replaying raw bytes.
			overflowed := p.broadcast(chunk)
			p.mu.Unlock()

			if notify {
				p.onActivity(bell)
			}
			closeOverflowed(overflowed)
		}
		if err != nil {
			exitCode, exitErr := p.PTY.ExitCode()
			if exitErr != nil {
				log.Printf("[conpty exit] Pane %s (root PID %d) read loop ended: %v (root exit code lookup failed: %v)", p.ID, p.PTY.Pid, err, exitErr)
			} else {
				log.Printf("[conpty exit] Pane %s (root PID %d) read loop ended: %v (root process exit code: %d)", p.ID, p.PTY.Pid, err, exitCode)
			}
			// The pipe closing does not always mean the process died: MSYS2's
			// -defterm runtime can detach a still-running shell from our
			// pseudo console (root exit code still STILL_ACTIVE=259). In that
			// case don't TerminateProcess a shell that never actually exited.
			stillActive = exitErr == nil && exitCode == stillActiveExitCode
			break
		}
	}

	if p.onExit != nil {
		go p.onExit(p.SessionID, p.ID, stillActive)
	}
}

// cloneLayout deep-copies a layout tree so callers can serialize it without
// holding the session manager lock.
func cloneLayout(n *LayoutNode) *LayoutNode {
	if n == nil {
		return nil
	}
	out := &LayoutNode{
		ID:        n.ID,
		Direction: n.Direction,
		Ratio:     n.Ratio,
	}
	if len(n.Children) > 0 {
		out.Children = make([]*LayoutNode, len(n.Children))
		for i, child := range n.Children {
			out.Children[i] = cloneLayout(child)
		}
	}
	return out
}

// snapshotSessionLocked returns a lock-free copy of a session suitable for
// JSON encoding after sm.mu is released. Copying is required because SplitPane
// and ClosePane mutate the live maps and pane geometry concurrently with HTTP
// handlers encoding the response.
func snapshotSessionLocked(s *Session) *Session {
	panes := make(map[string]*Pane, len(s.Panes))
	for id, p := range s.Panes {
		p.mu.Lock()
		panes[id] = &Pane{
			ID:        p.ID,
			SessionID: p.SessionID,
			WorkDir:   p.WorkDir,
			Command:   p.Command,
			Args:      append([]string(nil), p.Args...),
			Cols:      p.Cols,
			Rows:      p.Rows,
		}
		p.mu.Unlock()
	}
	tabs := make([]*Tab, len(s.Tabs))
	for i, t := range s.Tabs {
		tabs[i] = cloneTab(t)
	}
	return &Session{
		ID:        s.ID,
		Name:      s.Name,
		ProfileID: s.ProfileID,
		CreatedAt: s.CreatedAt,
		Panes:     panes,
		Tabs:      tabs,
		Warning:   s.Warning,
	}
}

// Snapshot copies a session so it can be encoded while others modify it.
func (sm *SessionManager) Snapshot(s *Session) *Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return snapshotSessionLocked(s)
}

func (sm *SessionManager) ListSessions() []*Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	list := make([]*Session, 0, len(sm.sessions))
	for _, s := range sm.sessions {
		list = append(list, snapshotSessionLocked(s))
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})

	return list
}

func (sm *SessionManager) GetSession(sessionID string) (*Session, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	sess, ok := sm.sessions[sessionID]
	return sess, ok
}

func (sm *SessionManager) GetPane(paneID string) (*Pane, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	pane, ok := sm.panes[paneID]
	return pane, ok
}

// ClosePane closes a pane and terminates its process. Use for user-initiated
// pane closure, where the underlying process should always be killed.
func (sm *SessionManager) ClosePane(sessionID, paneID string) error {
	return sm.closePaneInternal(sessionID, paneID, true)
}

// closePaneInternal tears down a pane's websocket/session state. When
// forceKill is false, the pane's process is left running instead of being
// terminated — used when the ConPTY pipe closed while the root process was
// still STILL_ACTIVE (see readLoop), so pmux doesn't kill a shell that never
// actually exited.
//
// Only in-memory bookkeeping happens under sm.mu: process termination, socket
// closes and config persistence all run after the lock is released so a slow
// Teardown cannot stall every other session operation.
func (sm *SessionManager) closePaneInternal(sessionID, paneID string, forceKill bool) error {
	sm.mu.Lock()

	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		return fmt.Errorf("session not found: %s", sessionID)
	}

	pane, ok := sess.Panes[paneID]
	if !ok {
		sm.mu.Unlock()
		return nil
	}

	clients := sm.detachPaneLocked(sess, pane)

	// If no panes left in session, close entire session
	sessionClosed := len(sess.Panes) == 0
	var snapshot []*config.SavedTab
	var seq uint64
	if sessionClosed {
		delete(sm.sessions, sessionID)
	} else {
		if tab := findTabByPane(sess, paneID); tab != nil {
			removePaneFromTabLocked(sess, tab, paneID)
		}
		snapshot, seq = persistLayoutLocked(sess)
	}
	sm.mu.Unlock()

	if pane.PTY != nil {
		if forceKill {
			pane.PTY.Close()
		} else {
			log.Printf("[conpty exit] Pane %s: root process still active, skipping TerminateProcess", paneID)
			pid := pane.PTY.Pid
			pane.PTY.CloseKeepProcess()
			sm.orphans.Track(pid, sessionID, paneID)
		}
	}

	closeClients(clients, "pane closed")

	if !sessionClosed {
		saveLayoutSnapshot(sess, snapshot, seq)
		sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": "close-pane"})
	}
	return nil
}

// detachPaneLocked unregisters a pane and returns its attached clients, which
// the caller closes (with the PTY) after releasing sm.mu.
func (sm *SessionManager) detachPaneLocked(sess *Session, pane *Pane) map[*websocket.Conn]*clientView {
	pane.CloseInput()
	delete(sess.Panes, pane.ID)
	delete(sm.panes, pane.ID)

	pane.mu.Lock()
	defer pane.mu.Unlock()
	clients := pane.Clients
	pane.Clients = make(map[*websocket.Conn]*clientView)
	return clients
}

// closeOverflowed disconnects clients that lost a message; they reconnect and
// are resynchronised.
func closeOverflowed(conns []*websocket.Conn) {
	for _, conn := range conns {
		_ = conn.Close(websocket.StatusTryAgainLater, "terminal output overflow; resync required")
	}
}

func closeClients(clients map[*websocket.Conn]*clientView, reason string) {
	for conn, cv := range clients {
		close(cv.ch)
		_ = conn.Close(websocket.StatusNormalClosure, reason)
	}
}

func (sm *SessionManager) CloseSession(sessionID string) error {
	sm.mu.Lock()
	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		return nil
	}

	type closingPane struct {
		pane    *Pane
		clients map[*websocket.Conn]*clientView
	}
	closing := make([]closingPane, 0, len(sess.Panes))
	for paneID, pane := range sess.Panes {
		pane.CloseInput()
		pane.mu.Lock()
		clients := pane.Clients
		pane.Clients = make(map[*websocket.Conn]*clientView)
		pane.mu.Unlock()
		closing = append(closing, closingPane{pane: pane, clients: clients})
		delete(sm.panes, paneID)
	}

	delete(sm.sessions, sessionID)
	sm.mu.Unlock()

	// Terminate processes and close sockets outside the manager lock.
	for _, cp := range closing {
		if cp.pane.PTY != nil {
			cp.pane.PTY.Close()
		}
		for conn, cv := range cp.clients {
			close(cv.ch)
			_ = conn.Close(websocket.StatusNormalClosure, "session closed")
		}
	}

	sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": "close-session"})
	return nil
}

// CloseAll terminates every pane and session. It is used on daemon shutdown so
// no ConPTY/root processes are left behind when the server exits.
func (sm *SessionManager) CloseAll() {
	type closingPane struct {
		pane    *Pane
		clients map[*websocket.Conn]*clientView
	}

	sm.mu.Lock()
	closing := make([]closingPane, 0)
	for _, sess := range sm.sessions {
		for paneID, pane := range sess.Panes {
			pane.CloseInput()
			pane.mu.Lock()
			clients := pane.Clients
			pane.Clients = make(map[*websocket.Conn]*clientView)
			pane.mu.Unlock()
			closing = append(closing, closingPane{pane: pane, clients: clients})
			delete(sm.panes, paneID)
		}
	}
	sm.sessions = make(map[string]*Session)
	sm.mu.Unlock()

	for _, cp := range closing {
		if cp.pane.PTY != nil {
			cp.pane.PTY.Close()
		}
		for conn, cv := range cp.clients {
			close(cv.ch)
			_ = conn.Close(websocket.StatusNormalClosure, "server shutting down")
		}
	}
}

func (sm *SessionManager) SetActivePane(sessionID, paneID string) error {
	sm.mu.Lock()
	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		return fmt.Errorf("session %s not found", sessionID)
	}
	tab := findTabByPane(sess, paneID)
	if tab == nil {
		sm.mu.Unlock()
		return fmt.Errorf("pane %s not found in session %s", paneID, sessionID)
	}
	if tab.ActivePaneID == paneID {
		sm.mu.Unlock()
		return nil
	}
	tab.ActivePaneID = paneID
	tabID := tab.ID
	sm.mu.Unlock()

	sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "tabId": tabID, "paneId": paneID, "action": "active-pane"})
	return nil
}

func removeLayoutNode(current *LayoutNode, targetID string) *LayoutNode {
	if current == nil {
		return nil
	}
	// Leaf Node
	if current.ID != "" {
		if current.ID == targetID {
			return nil
		}
		return current
	}

	// Branch Node
	var newChildren []*LayoutNode
	for _, child := range current.Children {
		cleaned := removeLayoutNode(child, targetID)
		if cleaned != nil {
			newChildren = append(newChildren, cleaned)
		}
	}

	if len(newChildren) == 0 {
		return nil
	}
	if len(newChildren) == 1 {
		// Single child remaining -> Collapse branch node and promote child,
		// which takes over the branch's share of its parent.
		newChildren[0].Ratio = current.Ratio
		return newChildren[0]
	}

	current.Children = newChildren
	return current
}

func convertToSavedLayoutNode(node *LayoutNode, panes map[string]*Pane) *config.SavedLayoutNode {
	if node == nil {
		return nil
	}
	if node.ID != "" {
		pane := panes[node.ID]
		if pane != nil {
			launch := launchSpec{pane.Command, pane.Args, pane.WorkDir}
			if pane.saved != nil {
				launch = *pane.saved
			}
			return &config.SavedLayoutNode{
				ID:      node.ID,
				Ratio:   node.Ratio,
				Command: launch.command,
				Args:    launch.args,
				WorkDir: launch.workDir,
			}
		}
		return &config.SavedLayoutNode{ID: node.ID, Ratio: node.Ratio}
	}

	var children []*config.SavedLayoutNode
	for _, child := range node.Children {
		children = append(children, convertToSavedLayoutNode(child, panes))
	}

	return &config.SavedLayoutNode{
		Direction: string(node.Direction),
		Ratio:     node.Ratio,
		Children:  children,
	}
}

// persistLayoutLocked snapshots the session's tabs for persistence. It must be
// called with sm.mu held (the layout trees are not safe to read otherwise); the
// returned value and sequence number can then be handed to saveLayoutSnapshot
// after unlocking.
func persistLayoutLocked(sess *Session) ([]*config.SavedTab, uint64) {
	if sess == nil || sess.noPersist || len(sess.Tabs) == 0 || len(sess.Panes) == 0 {
		return nil, 0 // Never wipe out a profile's saved layout blueprint when session ends or has no panes
	}
	seq := sess.layoutSeq.Add(1)
	tabs := make([]*config.SavedTab, 0, len(sess.Tabs))
	for _, t := range sess.Tabs {
		tabs = append(tabs, &config.SavedTab{Name: t.Name, Layout: convertToSavedLayoutNode(t.Layout, sess.Panes)})
	}
	return tabs, seq
}

// saveLayoutSnapshot persists a snapshot unless a newer one has already been
// taken, so concurrent pane closes/splits cannot write an older layout over a
// newer one.
func saveLayoutSnapshot(sess *Session, tabs []*config.SavedTab, seq uint64) {
	if sess == nil || len(tabs) == 0 {
		return
	}
	sess.persistMu.Lock()
	defer sess.persistMu.Unlock()
	if sess.layoutSeq.Load() != seq {
		return // a newer snapshot exists; it will (or did) persist itself
	}
	saveTabsToProfile(sess.ProfileID, tabs)
}

// saveTabsToProfile persists a tab snapshot to the profile with the given ID.
// Profiles are matched strictly by ID: a renamed session used to silently stop
// persisting because the name-based fallback no longer matched.
func saveTabsToProfile(profileID string, tabs []*config.SavedTab) {
	if profileID == "" || len(tabs) == 0 {
		return
	}

	updated := false
	err := config.Update(func(cfg *config.Config) error {
		for i := range cfg.Profiles {
			if cfg.Profiles[i].ID == profileID {
				cfg.Profiles[i].SavedTabs = tabs
				cfg.Profiles[i].SavedLayout = tabs[0].Layout
				updated = true
				return nil
			}
		}
		return config.ErrNoChange
	})
	if err != nil {
		log.Printf("[session persistence] failed to save layout for profile %s: %v", profileID, err)
		return
	}
	if updated {
		log.Printf("[session persistence] Saved tab layouts to profile (ProfileID: %s)", profileID)
	}
}
