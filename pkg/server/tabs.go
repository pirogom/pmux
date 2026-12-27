package server

import (
	"fmt"
	"slices"
	"strings"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

// maxTabNameRunes matches the session name limit.
const maxTabNameRunes = 256

func newTab(name, paneID string) *Tab {
	return &Tab{
		ID:           "tab_" + uuid.NewString(),
		Name:         name,
		Layout:       &LayoutNode{ID: paneID},
		ActivePaneID: paneID,
	}
}

func cloneTab(t *Tab) *Tab {
	return &Tab{ID: t.ID, Name: t.Name, Layout: cloneLayout(t.Layout), ActivePaneID: t.ActivePaneID}
}

func layoutContains(n *LayoutNode, paneID string) bool {
	if n == nil {
		return false
	}
	if n.ID != "" {
		return n.ID == paneID
	}
	return slices.ContainsFunc(n.Children, func(c *LayoutNode) bool { return layoutContains(c, paneID) })
}

// layoutLeafIDs returns the pane IDs of a layout tree in display order.
func layoutLeafIDs(n *LayoutNode) []string {
	if n == nil {
		return nil
	}
	if n.ID != "" {
		return []string{n.ID}
	}
	var ids []string
	for _, c := range n.Children {
		ids = append(ids, layoutLeafIDs(c)...)
	}
	return ids
}

func findTabByPane(sess *Session, paneID string) *Tab {
	for _, t := range sess.Tabs {
		if layoutContains(t.Layout, paneID) {
			return t
		}
	}
	return nil
}

func tabIndex(sess *Session, tabID string) int {
	return slices.IndexFunc(sess.Tabs, func(t *Tab) bool { return t.ID == tabID })
}

// removePaneFromTabLocked takes a pane out of a tab's layout, dropping the tab
// when it was its last pane.
func removePaneFromTabLocked(sess *Session, tab *Tab, paneID string) {
	tab.Layout = removeLayoutNode(tab.Layout, paneID)
	if tab.Layout == nil {
		sess.Tabs = slices.DeleteFunc(sess.Tabs, func(t *Tab) bool { return t == tab })
		return
	}
	if tab.ActivePaneID == paneID {
		tab.ActivePaneID = layoutLeafIDs(tab.Layout)[0]
	}
}

// updateTabs runs mutate on a session under the manager lock, then persists the
// tabs and notifies clients. mutate must leave the session untouched when it
// returns an error.
func (sm *SessionManager) updateTabs(sessionID, action string, mutate func(sess *Session) error) error {
	sm.mu.Lock()
	sess, ok := sm.sessions[sessionID]
	if !ok {
		sm.mu.Unlock()
		return fmt.Errorf("session not found: %s", sessionID)
	}
	if err := mutate(sess); err != nil {
		sm.mu.Unlock()
		return err
	}
	snapshot, seq := persistLayoutLocked(sess)
	sm.mu.Unlock()

	saveLayoutSnapshot(sess, snapshot, seq)
	sm.notifyChange("session_updated", map[string]interface{}{"sessionId": sessionID, "action": action})
	return nil
}

// CreateTab appends a tab holding one new pane that inherits the launch
// parameters of sourcePaneID (or of the first tab's active pane when empty).
func (sm *SessionManager) CreateTab(sessionID, sourcePaneID, command string, args []string, workDir string, cols, rows int) (*Tab, *Pane, error) {
	if sourcePaneID == "" {
		sm.mu.RLock()
		if sess, ok := sm.sessions[sessionID]; ok && len(sess.Tabs) > 0 {
			sourcePaneID = sess.Tabs[0].ActivePaneID
		}
		sm.mu.RUnlock()
	}

	pane, err := sm.spawnPaneFrom(sessionID, sourcePaneID, "pane_", command, args, workDir, cols, rows)
	if err != nil {
		return nil, nil, err
	}

	var created *Tab
	err = sm.updateTabs(sessionID, "tab-create", func(sess *Session) error {
		tab := newTab("", pane.ID)
		sess.Tabs = append(sess.Tabs, tab)
		sess.Panes[pane.ID] = pane
		sm.panes[pane.ID] = pane
		created = cloneTab(tab)
		return nil
	})
	if err != nil {
		pane.discard()
		return nil, nil, err
	}

	sm.startPane(pane)
	return created, pane, nil
}

// CloseTab terminates every pane of a tab. The last tab cannot be closed; close
// the session instead.
func (sm *SessionManager) CloseTab(sessionID, tabID string) error {
	type closingPane struct {
		pane    *Pane
		clients map[*websocket.Conn]*clientView
	}
	var closing []closingPane

	err := sm.updateTabs(sessionID, "tab-close", func(sess *Session) error {
		i := tabIndex(sess, tabID)
		if i < 0 {
			return fmt.Errorf("tab not found: %s", tabID)
		}
		if len(sess.Tabs) == 1 {
			return fmt.Errorf("cannot close the last tab; close the session instead")
		}
		for _, paneID := range layoutLeafIDs(sess.Tabs[i].Layout) {
			if pane, ok := sess.Panes[paneID]; ok {
				closing = append(closing, closingPane{pane: pane, clients: sm.detachPaneLocked(sess, pane)})
			}
		}
		sess.Tabs = slices.Delete(sess.Tabs, i, i+1)
		return nil
	})
	if err != nil {
		return err
	}

	for _, cp := range closing {
		if cp.pane.PTY != nil {
			cp.pane.PTY.Close()
		}
		closeClients(cp.clients, "tab closed")
	}
	return nil
}

// RenameTab sets a tab's name; an empty name restores the default label.
func (sm *SessionManager) RenameTab(sessionID, tabID, name string) error {
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > maxTabNameRunes {
		name = string(runes[:maxTabNameRunes])
	}
	return sm.updateTabs(sessionID, "tab-rename", func(sess *Session) error {
		i := tabIndex(sess, tabID)
		if i < 0 {
			return fmt.Errorf("tab not found: %s", tabID)
		}
		sess.Tabs[i].Name = name
		return nil
	})
}

// MoveTab moves a tab to the given position (clamped to the valid range).
func (sm *SessionManager) MoveTab(sessionID, tabID string, index int) error {
	return sm.updateTabs(sessionID, "tab-reorder", func(sess *Session) error {
		i := tabIndex(sess, tabID)
		if i < 0 {
			return fmt.Errorf("tab not found: %s", tabID)
		}
		tab := sess.Tabs[i]
		sess.Tabs = slices.Delete(sess.Tabs, i, i+1)
		index = max(0, min(index, len(sess.Tabs)))
		sess.Tabs = slices.Insert(sess.Tabs, index, tab)
		return nil
	})
}

// MovePaneToTab moves a pane next to the active pane of another tab, or into a
// new tab when targetTabID is empty, and returns the destination tab ID. Only
// the layout changes: the process and attached clients are untouched.
func (sm *SessionManager) MovePaneToTab(sessionID, paneID, targetTabID string) (string, error) {
	var destID string
	err := sm.updateTabs(sessionID, "tab-move-pane", func(sess *Session) error {
		source := findTabByPane(sess, paneID)
		if source == nil {
			return fmt.Errorf("pane not found: %s", paneID)
		}
		var target *Tab
		if targetTabID == "" {
			if source.Layout.ID == paneID {
				return fmt.Errorf("pane is already alone in its tab")
			}
			target = newTab("", paneID)
		} else {
			i := tabIndex(sess, targetTabID)
			if i < 0 {
				return fmt.Errorf("tab not found: %s", targetTabID)
			}
			target = sess.Tabs[i]
			if target == source {
				return fmt.Errorf("pane is already in that tab")
			}
		}

		removePaneFromTabLocked(sess, source, paneID)
		if targetTabID == "" {
			sess.Tabs = append(sess.Tabs, target)
		} else {
			anchor := target.ActivePaneID
			if !layoutContains(target.Layout, anchor) {
				anchor = layoutLeafIDs(target.Layout)[0]
			}
			target.Layout = insertLayoutNode(target.Layout, anchor, paneID, SplitVertical)
			target.ActivePaneID = paneID
		}
		destID = target.ID
		return nil
	})
	return destID, err
}

// PaneRatio sets the size share of the layout node spanning exactly Panes.
// Naming a node by its panes keeps a request built against an older layout from
// resizing an unrelated node.
type PaneRatio struct {
	Panes []string `json:"panes"`
	Ratio float64  `json:"ratio"`
}

func findNodeByLeaves(n *LayoutNode, want []string) *LayoutNode {
	if n == nil {
		return nil
	}
	leaves := layoutLeafIDs(n)
	if len(leaves) == len(want) && !slices.ContainsFunc(want, func(id string) bool { return !slices.Contains(leaves, id) }) {
		return n
	}
	for _, c := range n.Children {
		if found := findNodeByLeaves(c, want); found != nil {
			return found
		}
	}
	return nil
}

// SetRatios stores splitter positions so they are shared by every client,
// survive later splits and are saved with the profile.
func (sm *SessionManager) SetRatios(sessionID, tabID string, ratios []PaneRatio) error {
	return sm.updateTabs(sessionID, "tab-ratios", func(sess *Session) error {
		i := tabIndex(sess, tabID)
		if i < 0 {
			return fmt.Errorf("tab not found: %s", tabID)
		}
		for _, r := range ratios {
			if r.Ratio <= 0 || r.Ratio > 1 {
				return fmt.Errorf("ratio out of range: %v", r.Ratio)
			}
		}
		for _, r := range ratios {
			if node := findNodeByLeaves(sess.Tabs[i].Layout, r.Panes); node != nil {
				node.Ratio = r.Ratio
			}
		}
		return nil
	})
}

// MovePane re-splits targetPaneID and places paneID on the given side of it
// (left, right, top or bottom), in the same or another tab. It returns the
// destination tab ID.
func (sm *SessionManager) MovePane(sessionID, paneID, targetPaneID, side string) (string, error) {
	var destID string
	err := sm.updateTabs(sessionID, "tab-move-pane", func(sess *Session) error {
		var dir SplitDirection
		switch side {
		case "left", "right":
			dir = SplitVertical
		case "top", "bottom":
			dir = SplitHorizontal
		default:
			return fmt.Errorf("unknown side: %q", side)
		}
		source := findTabByPane(sess, paneID)
		target := findTabByPane(sess, targetPaneID)
		if source == nil || target == nil || paneID == targetPaneID {
			return fmt.Errorf("cannot move pane %s next to %s", paneID, targetPaneID)
		}
		removePaneFromTabLocked(sess, source, paneID)
		target.Layout = insertLayoutNode(target.Layout, targetPaneID, paneID, dir)
		if side == "left" || side == "top" {
			swapLayoutLeafIDs(target.Layout, paneID, targetPaneID)
		}
		target.ActivePaneID = paneID
		destID = target.ID
		return nil
	})
	return destID, err
}
