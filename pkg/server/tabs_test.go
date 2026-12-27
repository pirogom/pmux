package server

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"pmux/pkg/config"

	"github.com/coder/websocket"
)

func saveTestProfile(t *testing.T, prof config.Profile) {
	t.Helper()
	if err := config.SaveConfig(&config.Config{Profiles: []config.Profile{prof}, ServerPort: 4799}); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
}

func loadTestProfile(t *testing.T) config.Profile {
	t.Helper()
	cfg, err := config.LoadConfig()
	if err != nil || len(cfg.Profiles) == 0 {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	return cfg.Profiles[0]
}

func tabNames(tabs []*Tab) []string {
	names := make([]string, len(tabs))
	for i, t := range tabs {
		names[i] = t.Name
	}
	return names
}

func TestTabLifecycleAndRestore(t *testing.T) {
	saveTestProfile(t, config.Profile{ID: "tabs", Name: "Tabs", Command: "cmd.exe"})
	sm := NewSessionManager()
	defer sm.CloseAll()

	sess, p1, err := sm.CreateSession("tabs", "Tabs", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	first := sess.Tabs[0].ID

	if err := sm.CloseTab(sess.ID, first); err == nil {
		t.Fatalf("closing the last tab must fail")
	}

	second, p2, err := sm.CreateTab(sess.ID, p1.ID, "", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateTab failed: %v", err)
	}
	if p2.onActivity == nil {
		t.Errorf("a new tab's pane must report activity")
	}
	if p2.Command != "cmd.exe" {
		t.Errorf("new tab must inherit the source command, got %q", p2.Command)
	}
	p3, err := sm.SplitPane(sess.ID, p2.ID, SplitHorizontal, "", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("SplitPane failed: %v", err)
	}
	if got := layoutLeafIDs(sess.Tabs[1].Layout); !slices.Equal(got, []string{p2.ID, p3.ID}) {
		t.Fatalf("split must stay inside the parent's tab, got %v", got)
	}
	if err := sm.SwapPanePositions(sess.ID, p1.ID, p2.ID); err == nil {
		t.Errorf("swapping panes across tabs must fail")
	}

	if err := sm.RenameTab(sess.ID, second.ID, "  logs  "); err != nil {
		t.Fatalf("RenameTab failed: %v", err)
	}
	if err := sm.MoveTab(sess.ID, second.ID, -5); err != nil {
		t.Fatalf("MoveTab failed: %v", err)
	}
	if got := tabNames(sess.Tabs); !slices.Equal(got, []string{"logs", ""}) {
		t.Fatalf("unexpected tab order: %q", got)
	}

	prof := loadTestProfile(t)
	if len(prof.SavedTabs) != 2 || prof.SavedTabs[0].Name != "logs" || len(prof.SavedTabs[0].Layout.Children) != 2 {
		t.Fatalf("unexpected saved tabs: %+v", prof.SavedTabs)
	}
	if prof.SavedLayout == nil || len(prof.SavedLayout.Children) != 2 {
		t.Fatalf("SavedLayout must mirror the first tab, got %+v", prof.SavedLayout)
	}

	restored, _, err := sm.CreateSession("tabs", "Tabs 2", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if got := tabNames(restored.Tabs); !slices.Equal(got, []string{"logs", ""}) || len(restored.Panes) != 3 {
		t.Fatalf("restore mismatch: tabs %q, %d panes", got, len(restored.Panes))
	}

	if err := sm.CloseTab(sess.ID, second.ID); err != nil {
		t.Fatalf("CloseTab failed: %v", err)
	}
	if len(sess.Tabs) != 1 || len(sess.Panes) != 1 {
		t.Fatalf("expected one tab and pane, got %d/%d", len(sess.Tabs), len(sess.Panes))
	}
	if _, ok := sm.GetPane(p3.ID); ok {
		t.Errorf("closed tab's panes must be unregistered")
	}
}

func TestMovePaneToTab(t *testing.T) {
	sm := NewSessionManager()
	defer sm.CloseAll()

	sess, p1, err := sm.CreateSession("", "Move", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if _, err := sm.MovePaneToTab(sess.ID, p1.ID, ""); err == nil {
		t.Errorf("a lone pane cannot move to a new tab")
	}
	p2, err := sm.SplitPane(sess.ID, p1.ID, SplitVertical, "", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("SplitPane failed: %v", err)
	}
	first := sess.Tabs[0].ID

	newID, err := sm.MovePaneToTab(sess.ID, p2.ID, "")
	if err != nil {
		t.Fatalf("move to new tab failed: %v", err)
	}
	if len(sess.Tabs) != 2 || sess.Tabs[0].ActivePaneID != p1.ID || sess.Tabs[1].ID != newID {
		t.Fatalf("unexpected tabs after move: %+v", sess.Tabs)
	}
	if _, err := sm.MovePaneToTab(sess.ID, p2.ID, newID); err == nil {
		t.Errorf("moving within the same tab must fail")
	}

	// Moving the only pane out of the first tab removes that tab.
	if _, err := sm.MovePaneToTab(sess.ID, p1.ID, newID); err != nil {
		t.Fatalf("move to existing tab failed: %v", err)
	}
	if len(sess.Tabs) != 1 || tabIndex(sess, first) >= 0 {
		t.Fatalf("emptied tab must be removed: %+v", sess.Tabs)
	}
	if got := layoutLeafIDs(sess.Tabs[0].Layout); !slices.Equal(got, []string{p2.ID, p1.ID}) || sess.Tabs[0].ActivePaneID != p1.ID {
		t.Fatalf("unexpected merged tab: %v", got)
	}
}

// A profile saved by a version without tabs restores as a single tab.
func TestLegacySavedLayoutRestoresAsOneTab(t *testing.T) {
	leaf := &config.SavedLayoutNode{Command: "cmd.exe"}
	saveTestProfile(t, config.Profile{ID: "legacy", Name: "Legacy", Command: "cmd.exe", SavedLayout: &config.SavedLayoutNode{
		Direction: "vertical",
		Children:  []*config.SavedLayoutNode{leaf, leaf},
	}})
	sm := NewSessionManager()
	defer sm.CloseAll()

	sess, _, err := sm.CreateSession("legacy", "", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if len(sess.Tabs) != 1 || len(sess.Panes) != 2 {
		t.Fatalf("expected 1 tab with 2 panes, got %d/%d", len(sess.Tabs), len(sess.Panes))
	}
}

func TestRatiosSurviveSplitCloseAndRestore(t *testing.T) {
	saveTestProfile(t, config.Profile{ID: "ratio", Name: "Ratio", Command: "cmd.exe"})
	sm := NewSessionManager()
	defer sm.CloseAll()

	sess, p1, err := sm.CreateSession("ratio", "Ratio", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	p2, err := sm.SplitPane(sess.ID, p1.ID, SplitVertical, "", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("SplitPane failed: %v", err)
	}
	tab := sess.Tabs[0]
	if err := sm.SetRatios(sess.ID, tab.ID, []PaneRatio{{[]string{p1.ID}, 0.7}, {[]string{p2.ID}, 0.3}}); err != nil {
		t.Fatalf("SetRatios failed: %v", err)
	}
	p3, err := sm.SplitPane(sess.ID, p2.ID, SplitHorizontal, "", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("SplitPane failed: %v", err)
	}
	if got := tab.Layout.Children; got[0].Ratio != 0.7 || got[1].Ratio != 0.3 {
		t.Fatalf("split must keep existing ratios, got %v / %v", got[0].Ratio, got[1].Ratio)
	}
	if err := sm.ClosePane(sess.ID, p3.ID); err != nil {
		t.Fatalf("ClosePane failed: %v", err)
	}
	if got := tab.Layout.Children[1].Ratio; got != 0.3 {
		t.Fatalf("collapsed branch must hand its ratio to the survivor, got %v", got)
	}

	restored, _, err := sm.CreateSession("ratio", "Ratio 2", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if got := restored.Tabs[0].Layout.Children; got[0].Ratio != 0.7 || got[1].Ratio != 0.3 {
		t.Fatalf("leaf ratios must be restored, got %v / %v", got[0].Ratio, got[1].Ratio)
	}
}

func TestMovePaneBeside(t *testing.T) {
	sm := NewSessionManager()
	defer sm.CloseAll()

	sess, p1, err := sm.CreateSession("", "Beside", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	_, p2, err := sm.CreateTab(sess.ID, p1.ID, "", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateTab failed: %v", err)
	}
	if _, err := sm.MovePane(sess.ID, p2.ID, p1.ID, "middle"); err == nil {
		t.Errorf("unknown side must fail")
	}
	if _, err := sm.MovePane(sess.ID, p2.ID, p1.ID, "top"); err != nil {
		t.Fatalf("MovePane failed: %v", err)
	}
	if len(sess.Tabs) != 1 || sess.Tabs[0].Layout.Direction != SplitHorizontal {
		t.Fatalf("unexpected layout: %+v", sess.Tabs)
	}
	if got := layoutLeafIDs(sess.Tabs[0].Layout); !slices.Equal(got, []string{p2.ID, p1.ID}) {
		t.Fatalf("pane must be placed above the target, got %v", got)
	}
}

// A client that stops showing a pane must no longer hold its size up.
func TestHiddenViewportDoesNotCount(t *testing.T) {
	small, big := &clientView{cols: 70, rows: 20}, &clientView{cols: 140, rows: 40}
	p := &Pane{Cols: 140, Rows: 40, Clients: map[*websocket.Conn]*clientView{{}: small, {}: big}}
	big.cols, big.rows = 0, 0
	if cols, rows := p.canonicalSize(); cols != 70 || rows != 20 {
		t.Fatalf("expected the visible client's size, got %dx%d", cols, rows)
	}
	small.cols, small.rows = 0, 0
	if cols, rows := p.canonicalSize(); cols != 140 || rows != 40 {
		t.Fatalf("with nobody watching the size is kept, got %dx%d", cols, rows)
	}
}

func TestActivityThrottleAndQuietPeriod(t *testing.T) {
	now := time.Now()
	p := &Pane{quietUntil: now.Add(time.Second)}
	if p.activityDue(false, now) {
		t.Errorf("output during the quiet period must be ignored")
	}
	if !p.activityDue(true, now) {
		t.Errorf("a bell must be reported even when quiet")
	}
	later := now.Add(2 * time.Second)
	if !p.activityDue(false, later) || p.activityDue(false, later.Add(100*time.Millisecond)) {
		t.Errorf("output activity must be reported once per throttle window")
	}
}

// A folder that no longer exists must neither drop the other tabs nor be
// forgotten by the profile.
func TestRestoreSurvivesMissingFolder(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	saveTestProfile(t, config.Profile{ID: "gone", Name: "Gone", Command: "cmd.exe", SavedTabs: []*config.SavedTab{
		{Name: "a", Layout: &config.SavedLayoutNode{Command: "cmd.exe", WorkDir: gone}},
		{Name: "b", Layout: &config.SavedLayoutNode{Command: "cmd.exe"}},
	}})
	sm := NewSessionManager()
	defer sm.CloseAll()

	sess, p1, err := sm.CreateSession("gone", "", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if len(sess.Tabs) != 2 || sess.Warning == "" {
		t.Fatalf("expected both tabs and a warning, got %d tabs, %q", len(sess.Tabs), sess.Warning)
	}
	if _, err := sm.SplitPane(sess.ID, p1.ID, SplitVertical, "", nil, "", 80, 24); err != nil {
		t.Fatalf("SplitPane failed: %v", err)
	}
	saved := loadTestProfile(t).SavedTabs
	if len(saved) != 2 || saved[0].Layout.Children[0].WorkDir != gone {
		t.Fatalf("saved layout was damaged: %+v", saved)
	}
}

// When nothing can be launched as saved, the profile must be left alone.
func TestFailedRestoreDoesNotOverwriteProfile(t *testing.T) {
	bad := &config.SavedLayoutNode{Command: "pmux-no-such-program.exe"}
	saveTestProfile(t, config.Profile{ID: "bad", Name: "Bad", SavedTabs: []*config.SavedTab{
		{Name: "a", Layout: bad}, {Name: "b", Layout: bad},
	}})
	sm := NewSessionManager()
	defer sm.CloseAll()

	// The request's command differs from the profile's, so only it can start.
	sess, p1, err := sm.CreateSession("bad", "", "pmux-also-missing.exe", nil, "", 80, 24)
	if err == nil {
		t.Fatalf("expected creation to fail, got %d tabs / %s", len(sess.Tabs), p1.ID)
	}
	if got := loadTestProfile(t).SavedTabs; len(got) != 2 {
		t.Fatalf("saved tabs changed: %+v", got)
	}

	protected := &Session{noPersist: true, Tabs: []*Tab{{ID: "t", Layout: &LayoutNode{ID: "a"}}}, Panes: map[string]*Pane{"a": {ID: "a"}}}
	if tabs, _ := persistLayoutLocked(protected); tabs != nil {
		t.Fatalf("a stand-in session must not be persisted")
	}
}

// Renaming the only tab must not freeze the profile's command.
func TestLoneNamedTabFollowsProfile(t *testing.T) {
	saveTestProfile(t, config.Profile{ID: "lone", Name: "Lone", Command: "cmd.exe", SavedTabs: []*config.SavedTab{
		{Name: "x", Layout: &config.SavedLayoutNode{Command: "pmux-old-program.exe"}},
	}})
	sm := NewSessionManager()
	defer sm.CloseAll()

	sess, pane, err := sm.CreateSession("lone", "", "cmd.exe", nil, "", 80, 24)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if pane.Command != "cmd.exe" || sess.Tabs[0].Name != "x" || sess.Warning != "" {
		t.Fatalf("got command %q, tab %q, warning %q", pane.Command, sess.Tabs[0].Name, sess.Warning)
	}
}
