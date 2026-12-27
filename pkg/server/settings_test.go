package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pmux/pkg/config"
)

func TestSaveUISettings(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	s := NewServer(0)
	pane := newPane("p", "s", "", "cmd.exe", nil, 20, 5, nil, nil)
	defer pane.CloseInput()
	s.sessionMgr.panes["p"] = pane
	pane.feedScreen([]byte(strings.Repeat("line\r\n", 500)))
	before := len(pane.renderResync())

	post := func(body string) int {
		w := httptest.NewRecorder()
		s.handleSaveUISettings(w, httptest.NewRequest(http.MethodPost, "/api/config/ui", strings.NewReader(body)))
		return w.Code
	}
	if code := post(`{"theme":"dracula","scrollback":100,"cursorBlink":false,"shortcuts":{"tab.new":""}}`); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Theme != "dracula" || cfg.UI.Scrollback != 100 || cfg.UI.CursorBlink == nil || *cfg.UI.CursorBlink {
		t.Errorf("saved %+v", cfg.UI)
	}
	if after := len(pane.renderResync()); after >= before/2 {
		t.Errorf("history not trimmed: %d bytes, was %d", after, before)
	}
	if code := post(`{"fontSize":"big"}`); code != http.StatusBadRequest {
		t.Errorf("invalid body: status %d", code)
	}
}
