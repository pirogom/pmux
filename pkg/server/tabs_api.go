package server

import (
	"encoding/json"
	"net/http"
)

type tabRequest struct {
	SessionID    string      `json:"sessionId"`
	TabID        string      `json:"tabId"`
	PaneID       string      `json:"paneId"`
	TargetTabID  string      `json:"targetTabId"`
	TargetPaneID string      `json:"targetPaneId"`
	Side         string      `json:"side"`
	Ratios       []PaneRatio `json:"ratios"`
	SourcePaneID string      `json:"sourcePaneId"`
	Name         string      `json:"name"`
	Index        int         `json:"index"`
	Command      string      `json:"command"`
	Args         []string    `json:"args"`
	WorkDir      string      `json:"workDir"`
	Cols         int         `json:"cols"`
	Rows         int         `json:"rows"`
}

// handleTab decodes a tab request, runs op and writes its result as JSON.
func handleTab(w http.ResponseWriter, r *http.Request, op func(req tabRequest) (interface{}, error)) {
	var req tabRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result, err := op(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

var tabSuccess = map[string]bool{"success": true}

func (s *Server) handleTabCreate(w http.ResponseWriter, r *http.Request) {
	handleTab(w, r, func(req tabRequest) (interface{}, error) {
		tab, pane, err := s.sessionMgr.CreateTab(req.SessionID, req.SourcePaneID, req.Command, req.Args, req.WorkDir, req.Cols, req.Rows)
		if err != nil {
			return nil, err
		}
		return map[string]string{"tabId": tab.ID, "paneId": pane.ID}, nil
	})
}

func (s *Server) handleTabClose(w http.ResponseWriter, r *http.Request) {
	handleTab(w, r, func(req tabRequest) (interface{}, error) {
		return tabSuccess, s.sessionMgr.CloseTab(req.SessionID, req.TabID)
	})
}

func (s *Server) handleTabRename(w http.ResponseWriter, r *http.Request) {
	handleTab(w, r, func(req tabRequest) (interface{}, error) {
		return tabSuccess, s.sessionMgr.RenameTab(req.SessionID, req.TabID, req.Name)
	})
}

func (s *Server) handleTabReorder(w http.ResponseWriter, r *http.Request) {
	handleTab(w, r, func(req tabRequest) (interface{}, error) {
		return tabSuccess, s.sessionMgr.MoveTab(req.SessionID, req.TabID, req.Index)
	})
}

func (s *Server) handleTabMovePane(w http.ResponseWriter, r *http.Request) {
	handleTab(w, r, func(req tabRequest) (interface{}, error) {
		var tabID string
		var err error
		if req.TargetPaneID != "" {
			tabID, err = s.sessionMgr.MovePane(req.SessionID, req.PaneID, req.TargetPaneID, req.Side)
		} else {
			tabID, err = s.sessionMgr.MovePaneToTab(req.SessionID, req.PaneID, req.TargetTabID)
		}
		if err != nil {
			return nil, err
		}
		return map[string]string{"tabId": tabID}, nil
	})
}

func (s *Server) handleTabRatios(w http.ResponseWriter, r *http.Request) {
	handleTab(w, r, func(req tabRequest) (interface{}, error) {
		return tabSuccess, s.sessionMgr.SetRatios(req.SessionID, req.TabID, req.Ratios)
	})
}
