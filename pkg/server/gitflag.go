package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"pmux/pkg/gitflag"
)

const maxGitFlagsBodyBytes = 2 << 20 // 2 MiB

func (s *Server) handleGitFlagsLoad(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxGitFlagsBodyBytes)
	var req struct {
		WorkDir string `json:"workDir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.WorkDir) == "" {
		http.Error(w, "workDir is required", http.StatusBadRequest)
		return
	}
	hashes, err := gitflag.Load(req.WorkDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(hashes)
}

func (s *Server) handleGitFlagsSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxGitFlagsBodyBytes)
	var req struct {
		WorkDir string   `json:"workDir"`
		Hashes  []string `json:"hashes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.WorkDir) == "" {
		http.Error(w, "workDir is required", http.StatusBadRequest)
		return
	}
	if err := gitflag.Save(req.WorkDir, req.Hashes); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"success": true})
}
