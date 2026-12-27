package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"pmux/pkg/config"
	"pmux/pkg/git"
	"pmux/pkg/opendir"
	"pmux/pkg/ssh"
)

type Server struct {
	port         int
	token        string
	sessionMgr   *SessionManager
	srv          *http.Server
	eventClients map[*websocket.Conn]chan []byte
	eventMu      sync.Mutex
}

func NewServer(port int) *Server {
	if port < 1 || port > 65535 {
		port = 4799
	}
	s := &Server{
		port:         port,
		token:        MustToken(),
		sessionMgr:   NewSessionManager(),
		eventClients: make(map[*websocket.Conn]chan []byte),
	}
	s.sessionMgr.SetBroadcaster(s.BroadcastEvent)
	if cfg, err := config.LoadConfig(); err == nil {
		s.sessionMgr.SetScrollback(cfg.UI.ScrollbackLines())
	}
	return s
}

var wsWriteMu sync.Map // map[*websocket.Conn]*sync.Mutex

func safeWriteWS(conn *websocket.Conn, data []byte) error {
	return safeWriteWSMsg(conn, websocket.MessageText, data)
}

func safeWriteWSBinary(conn *websocket.Conn, data []byte) error {
	return safeWriteWSMsg(conn, websocket.MessageBinary, data)
}

func safeWriteWSMsg(conn *websocket.Conn, msgType websocket.MessageType, data []byte) error {
	if conn == nil {
		return nil
	}
	muVal, _ := wsWriteMu.LoadOrStore(conn, &sync.Mutex{})
	mu := muVal.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return conn.Write(ctx, msgType, data)
}

func removeWSConn(conn *websocket.Conn) {
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		wsWriteMu.Delete(conn)
	}
}

func (s *Server) BroadcastEvent(eventType string, data interface{}) {
	msg, err := json.Marshal(map[string]interface{}{
		"type": eventType,
		"data": data,
	})
	if err != nil {
		return
	}

	// Each client has its own bounded queue drained by a single writer
	// goroutine. Broadcasting is non-blocking, so a slow client can never
	// spawn goroutines or stall the session manager; it simply misses events
	// and recovers on reconnect.
	s.eventMu.Lock()
	for _, ch := range s.eventClients {
		select {
		case ch <- msg:
		default:
		}
	}
	s.eventMu.Unlock()
}

func (s *Server) GetSessionManager() *SessionManager {
	return s.sessionMgr
}

func (s *Server) Start() error {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/sessions", s.handleSessions)
	mux.HandleFunc("POST /api/sessions", s.handleSessions)
	mux.HandleFunc("POST /api/sessions/split", s.handleSplit)
	mux.HandleFunc("POST /api/sessions/close-pane", s.handleClosePane)
	mux.HandleFunc("POST /api/sessions/swap-pane", s.handleSwapPane)
	mux.HandleFunc("POST /api/sessions/close-session", s.handleCloseSession)
	mux.HandleFunc("POST /api/sessions/rename", s.handleRenameSession)
	mux.HandleFunc("POST /api/sessions/active-pane", s.handleSetActivePane)
	mux.HandleFunc("POST /api/sessions/open-work-folder", s.handleOpenWorkFolder)
	mux.HandleFunc("POST /api/sessions/tabs/create", s.handleTabCreate)
	mux.HandleFunc("POST /api/sessions/tabs/close", s.handleTabClose)
	mux.HandleFunc("POST /api/sessions/tabs/rename", s.handleTabRename)
	mux.HandleFunc("POST /api/sessions/tabs/reorder", s.handleTabReorder)
	mux.HandleFunc("POST /api/sessions/tabs/move-pane", s.handleTabMovePane)
	mux.HandleFunc("POST /api/sessions/tabs/ratios", s.handleTabRatios)
	mux.HandleFunc("GET /api/profiles", s.handleProfiles)
	mux.HandleFunc("POST /api/profiles", s.handleProfiles)
	mux.HandleFunc("POST /api/profiles/delete", s.handleProfileDelete)
	mux.HandleFunc("POST /api/profiles/move", s.handleProfileMove)
	mux.HandleFunc("POST /api/profiles/notify-change", s.handleProfilesNotifyChange)
	mux.HandleFunc("POST /api/profile-folders/create", s.handleProfileFolderCreate)
	mux.HandleFunc("POST /api/profile-folders/rename", s.handleProfileFolderRename)
	mux.HandleFunc("POST /api/profile-folders/delete", s.handleProfileFolderDelete)
	mux.HandleFunc("POST /api/profile-folders/reorder", s.handleProfileFolderReorder)
	mux.HandleFunc("GET /api/git/status", s.handleGitStatus)
	mux.HandleFunc("GET /api/git/log", s.handleGitLog)
	mux.HandleFunc("GET /api/git/diff", s.handleGitDiff)
	mux.HandleFunc("GET /api/git/show", s.handleGitShow)
	mux.HandleFunc("GET /api/git/branches", s.handleGitBranches)
	mux.HandleFunc("GET /api/git/remotes", s.handleGitRemotes)
	mux.HandleFunc("POST /api/git/push", s.handleGitPush)
	mux.HandleFunc("POST /api/git/pull", s.handleGitPull)
	mux.HandleFunc("POST /api/git/fetch", s.handleGitFetch)
	mux.HandleFunc("POST /api/git/commit", s.handleGitCommit)
	mux.HandleFunc("POST /api/git/stage", s.handleGitStage)
	mux.HandleFunc("POST /api/git/unstage", s.handleGitUnstage)
	mux.HandleFunc("POST /api/git/stage-all", s.handleGitStageAll)
	mux.HandleFunc("POST /api/git/checkout", s.handleGitCheckout)
	mux.HandleFunc("GET /api/ssh/config", s.handleSSHConfig)
	mux.HandleFunc("POST /api/ssh/config", s.handleSSHConfig)
	mux.HandleFunc("POST /api/ssh/export", s.handleSSHExport)
	mux.HandleFunc("POST /api/ssh/import", s.handleSSHImport)
	mux.HandleFunc("POST /api/config/git-poll-interval", s.handleSaveGitPollInterval)
	mux.HandleFunc("POST /api/config/ui", s.handleSaveUISettings)
	mux.HandleFunc("GET /api/config", s.handleGetConfig)
	mux.HandleFunc("POST /api/todo/load", s.handleTodoLoad)
	mux.HandleFunc("POST /api/todo/save", s.handleTodoSave)
	mux.HandleFunc("POST /api/note/load", s.handleNoteLoad)
	mux.HandleFunc("POST /api/note/save", s.handleNoteSave)
	mux.HandleFunc("POST /api/git/flags/load", s.handleGitFlagsLoad)
	mux.HandleFunc("POST /api/git/flags/save", s.handleGitFlagsSave)
	mux.HandleFunc("POST /api/server/kill", s.handleKillServer)
	mux.HandleFunc("GET /ws/pane/", s.handleWSPane)
	mux.HandleFunc("GET /ws/events", s.handleWSEvents)

	s.srv = &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", s.port),
		Handler:           corsMiddleware(s.authMiddleware(limitBodyMiddleware(mux))),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	log.Printf("[pmux server] Started listening on http://127.0.0.1:%d", s.port)
	return s.srv.ListenAndServe()
}

// maxRequestBodyBytes caps every API request body. Individual handlers (todo,
// note) may impose a smaller limit.
const maxRequestBodyBytes = 16 << 20 // 16 MiB

func limitBodyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// Shutdown closes every pane/process and stops the HTTP server. It is safe to
// call from a signal handler or from the /api/server/kill goroutine.
func (s *Server) Shutdown() {
	s.sessionMgr.CloseAll()
	s.sessionMgr.ShutdownOrphans()

	// Wake up event-stream readers so http.Server.Shutdown can complete.
	s.eventMu.Lock()
	for conn := range s.eventClients {
		_ = conn.Close(websocket.StatusNormalClosure, "server shutting down")
	}
	s.eventMu.Unlock()

	if s.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.srv.Shutdown(ctx)
	}
}

// StopServer asks the daemon listening on port to shut down. It is used by the
// CLI so `pmux --stop --port N` targets the same port it checked.
func StopServer(port int) error {
	token, err := GetToken()
	if err != nil || token == "" {
		return errNoToken
	}
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/server/kill", port), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	return nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "ok",
		"time":   time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		sessions := s.sessionMgr.ListSessions()
		_ = json.NewEncoder(w).Encode(sessions)
	case http.MethodPost:
		var req struct {
			ProfileID string   `json:"profileId"`
			Name      string   `json:"name"`
			Command   string   `json:"command"`
			Args      []string `json:"args"`
			WorkDir   string   `json:"workDir"`
			Cols      int      `json:"cols"`
			Rows      int      `json:"rows"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		sess, pane, err := s.sessionMgr.CreateSession(req.ProfileID, req.Name, req.Command, req.Args, req.WorkDir, req.Cols, req.Rows)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// The live session changes as soon as a shell exits: encode a copy.
		snapshot := s.sessionMgr.Snapshot(sess)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"session": snapshot,
			"pane":    snapshot.Panes[pane.ID],
		})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSplit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		SessionID    string         `json:"sessionId"`
		ParentPaneID string         `json:"parentPaneId"`
		Direction    SplitDirection `json:"direction"`
		Command      string         `json:"command"`
		Args         []string       `json:"args"`
		WorkDir      string         `json:"workDir"`
		Cols         int            `json:"cols"`
		Rows         int            `json:"rows"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	pane, err := s.sessionMgr.SplitPane(req.SessionID, req.ParentPaneID, req.Direction, req.Command, req.Args, req.WorkDir, req.Cols, req.Rows)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(pane)
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	cfg, err := config.LoadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(cfg)
}

// handleSaveUISettings replaces the UI settings and tells every window.
func (s *Server) handleSaveUISettings(w http.ResponseWriter, r *http.Request) {
	var ui config.UISettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&ui); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ui.Normalize()
	if err := config.Update(func(cfg *config.Config) error {
		cfg.UI = ui
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.sessionMgr.SetScrollback(ui.ScrollbackLines())
	s.BroadcastEvent("config_updated", nil)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleSaveGitPollInterval(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Interval int `json:"interval"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Interval < 1 {
		req.Interval = 1
	} else if req.Interval > 10 {
		req.Interval = 10
	}
	if err := config.Update(func(cfg *config.Config) error {
		cfg.GitPollInterval = req.Interval
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.BroadcastEvent("config_updated", map[string]interface{}{"gitPollInterval": req.Interval})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleClosePane(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		SessionID string `json:"sessionId"`
		PaneID    string `json:"paneId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	err := s.sessionMgr.ClosePane(req.SessionID, req.PaneID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleSwapPane(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		SessionID    string `json:"sessionId"`
		PaneID       string `json:"paneId"`
		TargetPaneID string `json:"targetPaneId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if err := s.sessionMgr.SwapPanePositions(req.SessionID, req.PaneID, req.TargetPaneID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleRenameSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		SessionID string `json:"sessionId"`
		NewName   string `json:"newName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	err := s.sessionMgr.RenameSession(req.SessionID, req.NewName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleCloseSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	err := s.sessionMgr.CloseSession(req.SessionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleSetActivePane(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionID string `json:"sessionId"`
		PaneID    string `json:"paneId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
		_ = s.sessionMgr.SetActivePane(req.SessionID, req.PaneID)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// handleOpenWorkFolder opens the given work directory in the OS file manager,
// mirroring the App.OpenWorkFolder Wails binding.
func (s *Server) handleOpenWorkFolder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string `json:"workDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := opendir.Open(req.WorkDir); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleProfilesNotifyChange(w http.ResponseWriter, r *http.Request) {
	s.BroadcastEvent("profiles_updated", nil)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleProfiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost {
		var p config.Profile
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		p.Name = strings.TrimSpace(p.Name)
		runes := []rune(p.Name)
		if len(runes) > 256 {
			p.Name = string(runes[:256])
		}

		if err := config.Update(func(cfg *config.Config) error {
			cfg.UpsertProfile(p)
			return nil
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.BroadcastEvent("profiles_updated", nil)
		_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
		return
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(cfg.Profiles)
}

func (s *Server) handleProfileDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.ID == "" {
		http.Error(w, "missing profile id", http.StatusBadRequest)
		return
	}
	if err := config.Update(func(cfg *config.Config) error {
		cfg.DeleteProfile(req.ID)
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.BroadcastEvent("profiles_updated", nil)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleProfileMove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ProfileID string `json:"profileId"`
		FolderID  string `json:"folderId"`
		Index     int    `json:"index"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := config.Update(func(cfg *config.Config) error {
		cfg.MoveProfile(req.ProfileID, req.FolderID, req.Index)
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.BroadcastEvent("profiles_updated", nil)
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleProfileFolderCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var id string
	if err := config.Update(func(cfg *config.Config) error {
		id = cfg.CreateFolder(req.Name)
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.BroadcastEvent("profiles_updated", nil)
	_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
}

func (s *Server) handleProfileFolderRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := config.Update(func(cfg *config.Config) error {
		cfg.RenameFolder(req.ID, req.Name)
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.BroadcastEvent("profiles_updated", nil)
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleProfileFolderDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := config.Update(func(cfg *config.Config) error {
		cfg.DeleteFolder(req.ID)
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.BroadcastEvent("profiles_updated", nil)
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleProfileFolderReorder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := config.Update(func(cfg *config.Config) error {
		cfg.ReorderProfileFolders(req.IDs)
		return nil
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.BroadcastEvent("profiles_updated", nil)
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleGitStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dir := r.URL.Query().Get("dir")
	res := git.GetStatus(dir)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitLog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dir := r.URL.Query().Get("dir")
	before := r.URL.Query().Get("before")
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	page, err := git.GetLogPage(dir, limit, before)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(page)
}

func (s *Server) handleGitDiff(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dir := r.URL.Query().Get("dir")
	path := r.URL.Query().Get("path")
	res := git.GetDiff(dir, path)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitShow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dir := r.URL.Query().Get("dir")
	hash := r.URL.Query().Get("hash")
	res := git.GetCommitDetail(dir, hash)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitBranches(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dir := r.URL.Query().Get("dir")
	branches, err := git.GetBranches(dir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(branches)
}

func (s *Server) handleGitRemotes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	dir := r.URL.Query().Get("dir")
	remotes, err := git.GetRemotes(dir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(remotes)
}

func (s *Server) handleGitPush(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string `json:"workDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.Push(req.WorkDir)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitPull(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string `json:"workDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.Pull(req.WorkDir)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitFetch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string `json:"workDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.Fetch(req.WorkDir)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitCommit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string `json:"workDir"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.Commit(req.WorkDir, req.Message)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitStage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string   `json:"workDir"`
		Paths   []string `json:"paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.Stage(req.WorkDir, req.Paths)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitUnstage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string   `json:"workDir"`
		Paths   []string `json:"paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.Unstage(req.WorkDir, req.Paths)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitStageAll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string `json:"workDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.StageAll(req.WorkDir)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleGitCheckout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var req struct {
		WorkDir string `json:"workDir"`
		Branch  string `json:"branch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := git.Checkout(req.WorkDir, req.Branch)
	_ = json.NewEncoder(w).Encode(res)
}

// handleSSHConfig loads (GET) or saves (POST) the global ssh config,
// mirroring the App.GetSSHConfig / App.SaveSSHConfig Wails bindings so the
// frontend can also work through the daemon HTTP API.
func (s *Server) handleSSHConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost {
		var cfg ssh.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := ssh.Save(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
		return
	}

	cfg, err := ssh.Load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(cfg)
}

// handleSSHExport encrypts the ssh config with the given password and returns
// the export file bytes as base64 (the GUI process opens a save dialog and
// writes the file in the Wails binding path).
func (s *Server) handleSSHExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cfg, err := ssh.Load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data, err := ssh.Export(cfg, req.Password)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"data": base64.StdEncoding.EncodeToString(data)})
}

// handleSSHImport decrypts an uploaded export file (base64) with the given
// password and replaces the current ssh config.
func (s *Server) handleSSHImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password string `json:"password"`
		Data     string `json:"data"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil {
		http.Error(w, "invalid export data", http.StatusBadRequest)
		return
	}
	cfg, err := ssh.Import(data, req.Password)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := ssh.Save(cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func (s *Server) handleKillServer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "server shutting down"})

	// Broadcast shutdown event to all connected GUI clients so they exit
	s.BroadcastEvent("server_shutdown", map[string]string{"reason": "killed by stop/kill command"})

	go func() {
		time.Sleep(500 * time.Millisecond)
		s.Shutdown()
		os.Exit(0)
	}()
}

type WSIncomingMsg struct {
	Type string `json:"type"` // "input" or "resize"
	Data string `json:"data"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func (s *Server) handleWSPane(w http.ResponseWriter, r *http.Request) {
	paneID := strings.TrimPrefix(r.URL.Path, "/ws/pane/")
	pane, ok := s.sessionMgr.GetPane(paneID)
	if !ok {
		log.Printf("[ws 404] Pane not found: %s", paneID)
		http.Error(w, "Pane not found", http.StatusNotFound)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: wsOriginPatterns,
	})
	if err != nil {
		log.Printf("WS Accept error for pane %s: %v", paneID, err)
		return
	}
	conn.SetReadLimit(16 * 1024 * 1024) // 16MB limit for terminal paste/inputs
	defer removeWSConn(conn)

	// Register the client AND snapshot the resync under a single pane.mu hold.
	// The read loop feeds the screen model and broadcasts each chunk under the
	// same lock, so this snapshot and the client's live stream can never overlap:
	// a chunk is either captured by the resync (and not queued live to this
	// client) or queued live (and not in the resync) — never both. Registering
	// and rendering in separate lock holds let startup output land in both paths
	// at once, doubling it and ghosting freshly created panes.
	sendCh := make(chan outMsg, 1024)
	var canonicalCols, canonicalRows int
	var resync []byte
	pane.mu.Lock()
	pane.Clients[conn] = &clientView{conn: conn, ch: sendCh}
	canonicalCols, canonicalRows = pane.Cols, pane.Rows
	resync = pane.renderResync()
	pane.mu.Unlock()

	defer func() {
		s.sessionMgr.HandleClientDetach(paneID, conn)
	}()

	// Tell the client the pane's canonical terminal size BEFORE the
	// history replay, so it can size its terminal buffer correctly.
	// Clients whose viewport is smaller than this size render a clipped
	// viewport into the canonical screen (tmux `window-size largest` model).
	if canonicalCols >= 10 && canonicalRows >= 3 {
		if sizeMsg, err := json.Marshal(map[string]interface{}{"type": "pane-size", "cols": canonicalCols, "rows": canonicalRows}); err == nil {
			_ = safeWriteWS(conn, sizeMsg)
		}
	}

	// Resynchronise the client from the parsed shadow screen model (both
	// buffers, scrollback, cursor and modes) instead of replaying the raw byte ring. Replaying
	// raw bytes on top of a live terminal diverges from the actual screen for
	// incremental TUI updates (claude, vim, ...), which is what left ghosting
	// after a sleep/wake reconnect. The client resets its terminal on connect and
	// writes this stream. No ConPTY redraw follows: the host emits nothing for a
	// shell screen, and makes full-screen programs repaint at two widths.
	if len(resync) > 0 {
		_ = safeWriteWSBinary(conn, resync)
	}
	// Explicit end-of-history marker: the client can stop suppressing xterm
	// auto-replies immediately instead of guessing with a timeout. "exact" tells
	// it that no redraw is needed, unlike with older daemons.
	if endMsg, err := json.Marshal(map[string]interface{}{"type": "history-end", "exact": true}); err == nil {
		_ = safeWriteWS(conn, endMsg)
	}

	// Dedicated non-blocking writer pump: coalesces queued chunks into unified frames
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-sendCh:
				if !ok {
					return
				}
				var buf bytes.Buffer
				var control []byte // the control message that ended the output

			drainLoop:
				for {
					if msg.control {
						control = msg.data
						break
					}
					buf.Write(msg.data)
					if buf.Len() >= 128*1024 {
						break
					}
					select {
					case msg, ok = <-sendCh:
						if !ok {
							break drainLoop
						}
					default:
						break drainLoop
					}
				}

				var err error
				if buf.Len() > 0 {
					err = safeWriteWSBinary(conn, buf.Bytes())
				}
				if err == nil && control != nil {
					err = safeWriteWS(conn, control)
				}
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	// Incoming message loop (Inputs & Resizes)
	for {
		mt, msg, err := conn.Read(r.Context())
		if err != nil {
			break
		}
		if mt == websocket.MessageText {
			var wsMsg WSIncomingMsg
			if err := json.Unmarshal(msg, &wsMsg); err == nil {
				switch wsMsg.Type {
				case "input":
					pane.WriteInput([]byte(wsMsg.Data))
				case "resize":
					// Per-client viewport resize: the ConPTY is resized only
					// when the canonical (largest client) size changes.
					if wsMsg.Cols > 0 && wsMsg.Rows > 0 {
						s.sessionMgr.HandleClientResize(paneID, conn, wsMsg.Cols, wsMsg.Rows)
					}
				case "hide":
					s.sessionMgr.HandleClientHidden(paneID, conn)
				case "clear-scrollback":
					pane.clearScrollback()
				case "redraw":
					// Explicit user-requested redraw (manual refresh): update
					// the client's viewport first, then force a full redraw
					// of the ConPTY at the canonical size.
					if wsMsg.Cols > 0 && wsMsg.Rows > 0 {
						pane.resyncClient(conn)
						cCols, cRows := s.sessionMgr.HandleClientResize(paneID, conn, wsMsg.Cols, wsMsg.Rows)
						if pane.PTY != nil && cCols >= 10 && cRows >= 3 {
							pane.TriggerForceRedraw(cCols, cRows)
						}
					}
				}
			} else {
				// Raw string input fallback
				pane.WriteInput(msg)
			}
		}
	}
}

func (s *Server) handleWSEvents(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: wsOriginPatterns,
	})
	if err != nil {
		log.Printf("WS Event Accept error: %v", err)
		return
	}
	conn.SetReadLimit(16 * 1024 * 1024)
	defer removeWSConn(conn)

	// One bounded queue per client, drained by a single writer goroutine.
	// Sends from BroadcastEvent are non-blocking, so a slow client cannot
	// accumulate goroutines or stall the daemon.
	ch := make(chan []byte, 256)
	s.eventMu.Lock()
	s.eventClients[conn] = ch
	s.eventMu.Unlock()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				if err := safeWriteWS(conn, msg); err != nil {
					cancel()
					_ = conn.Close(websocket.StatusInternalError, "event stream write failed")
					return
				}
			}
		}
	}()

	defer func() {
		s.eventMu.Lock()
		delete(s.eventClients, conn)
		close(ch)
		s.eventMu.Unlock()
	}()

	for {
		if _, _, err := conn.Read(r.Context()); err != nil {
			break
		}
	}
}

var (
	portCacheMu  sync.Mutex
	portCacheVal int
	portCacheAt  time.Time
)

// GetServerPort returns the configured daemon port. The value is cached
// briefly because this is called on every GUI binding/request and reading the
// config now takes a cross-process file lock.
func GetServerPort() int {
	portCacheMu.Lock()
	defer portCacheMu.Unlock()

	if portCacheVal > 0 && time.Since(portCacheAt) < 5*time.Second {
		return portCacheVal
	}

	cfg, err := config.LoadConfig()
	if err != nil || cfg == nil || cfg.ServerPort <= 0 {
		return 4799
	}
	portCacheVal = cfg.ServerPort
	portCacheAt = time.Now()
	return portCacheVal
}

func IsServerRunning(port int) bool {
	token, err := GetToken()
	if err != nil || token == "" {
		return false
	}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/health", port), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)

	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func EnsureServerRunning(port int) error {
	if IsServerRunning(port) {
		return nil
	}

	token, err := GetToken()
	if err != nil || token == "" {
		return errNoToken
	}

	// Spawn independent background server daemon process
	execPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	cmd := exec.Command(execPath, "--server", "--port", strconv.Itoa(port))
	// Pass the token explicitly so both processes agree even if ~/.pmux is not
	// writable.
	cmd.Env = append(os.Environ(), "PMUX_TOKEN="+token)
	prepareCommand(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start background server daemon: %w", err)
	}

	// Wait up to 3 seconds for server daemon to respond
	for i := 0; i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		if IsServerRunning(port) {
			return nil
		}
	}

	return fmt.Errorf("background server daemon failed to start on port %d", port)
}
