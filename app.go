package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"pmux/pkg/config"
	"pmux/pkg/git"
	"pmux/pkg/opendir"
	"pmux/pkg/profile"
	"pmux/pkg/server"
	"pmux/pkg/ssh"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// App struct
type App struct {
	ctx context.Context
	// port overrides the configured daemon port when set (--port).
	port int
}

// NewApp creates a new App application struct
func NewApp() *App {
	return &App{}
}

// NewAppWithPort creates an App that talks to the daemon on the given port,
// honoring an explicit --port flag.
func NewAppWithPort(port int) *App {
	return &App{port: port}
}

func (a *App) daemonPort() int {
	if a.port > 0 {
		return a.port
	}
	return server.GetServerPort()
}

// daemonHTTPClient is used for every call to the background daemon. A timeout
// is mandatory: without one a hung daemon would freeze the GUI forever.
var daemonHTTPClient = &http.Client{Timeout: 15 * time.Second}

// daemonRequest performs an authenticated request against the local daemon.
func (a *App) daemonRequest(method, path string, body []byte) (*http.Response, error) {
	port := a.daemonPort()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token, err := server.GetToken(); err == nil && token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return daemonHTTPClient.Do(req)
}

// postJSON marshals body, POSTs it to the daemon and returns the response.
func (a *App) postJSON(path string, body interface{}) (*http.Response, error) {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	return a.daemonRequest(http.MethodPost, path, data)
}

// checkResponse converts a non-2xx daemon response into an error so callers do
// not report success when the daemon rejected the request.
func checkResponse(resp *http.Response, what string) error {
	if resp == nil {
		return fmt.Errorf("%s: empty response", what)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	detail := strings.TrimSpace(string(body))
	if detail == "" {
		detail = resp.Status
	}
	return fmt.Errorf("%s: %s", what, detail)
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	// 1. Load config
	_, _ = config.LoadConfig()

	// 2. Ensure background server is running
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)
}

func (a *App) GetConfig() (*config.Config, error) {
	return config.LoadConfig()
}

// GetServerToken exposes the local daemon auth token to the webview so it can
// authenticate its HTTP/WebSocket calls. The token file is readable only by
// the current OS user.
func (a *App) GetServerToken() string {
	return server.MustToken()
}

func (a *App) RenameSession(sessionID, newName string) error {
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	resp, err := a.postJSON("/api/sessions/rename", map[string]string{
		"sessionId": sessionID,
		"newName":   newName,
	})
	if err != nil {
		return fmt.Errorf("failed to rename session: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("failed to rename session: %s", string(body))
	}
	return nil
}

func (a *App) SaveGitPollInterval(interval int) error {
	if interval < 1 {
		interval = 1
	} else if interval > 10 {
		interval = 10
	}
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	resp, err := a.postJSON("/api/config/git-poll-interval", map[string]int{"interval": interval})
	if err != nil {
		return fmt.Errorf("failed to save git poll interval: %w", err)
	}
	defer resp.Body.Close()
	return checkResponse(resp, "failed to save git poll interval")
}

func (a *App) SaveProfile(p config.Profile) error {
	if err := config.Update(func(cfg *config.Config) error {
		cfg.UpsertProfile(p)
		return nil
	}); err != nil {
		return err
	}
	a.notifyProfilesChanged()
	return nil
}

func (a *App) DeleteProfile(id string) error {
	if err := config.Update(func(cfg *config.Config) error {
		cfg.DeleteProfile(id)
		return nil
	}); err != nil {
		return err
	}
	a.notifyProfilesChanged()
	return nil
}

func (a *App) notifyProfilesChanged() {
	resp, err := a.postJSON("/api/profiles/notify-change", nil)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

func (a *App) CreateProfileFolder(name string) error {
	if err := config.Update(func(cfg *config.Config) error {
		cfg.CreateFolder(name)
		return nil
	}); err != nil {
		return err
	}
	a.notifyProfilesChanged()
	return nil
}

func (a *App) RenameProfileFolder(id, name string) error {
	if err := config.Update(func(cfg *config.Config) error {
		cfg.RenameFolder(id, name)
		return nil
	}); err != nil {
		return err
	}
	a.notifyProfilesChanged()
	return nil
}

func (a *App) DeleteProfileFolder(id string) error {
	if err := config.Update(func(cfg *config.Config) error {
		cfg.DeleteFolder(id)
		return nil
	}); err != nil {
		return err
	}
	a.notifyProfilesChanged()
	return nil
}

func (a *App) MoveProfile(profileID, folderID string, index int) error {
	if err := config.Update(func(cfg *config.Config) error {
		cfg.MoveProfile(profileID, folderID, index)
		return nil
	}); err != nil {
		return err
	}
	a.notifyProfilesChanged()
	return nil
}

func (a *App) ReorderProfileFolders(ids []string) error {
	if err := config.Update(func(cfg *config.Config) error {
		cfg.ReorderProfileFolders(ids)
		return nil
	}); err != nil {
		return err
	}
	a.notifyProfilesChanged()
	return nil
}

func (a *App) GetProfiles() ([]config.Profile, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, err
	}
	return cfg.Profiles, nil
}

func (a *App) GetDetectedProfiles() []config.Profile {
	return profile.DetectProfiles()
}

func (a *App) GetServerPort() int {
	return a.daemonPort()
}

func (a *App) GetGitStatus(workDir string) git.GitStatusResult {
	return git.GetStatus(workDir)
}

func (a *App) GitPush(workDir string) git.GitOpResult {
	return git.Push(workDir)
}

func (a *App) GitPull(workDir string) git.GitOpResult {
	return git.Pull(workDir)
}

func (a *App) GitFetch(workDir string) git.GitOpResult {
	return git.Fetch(workDir)
}

func (a *App) GitCommit(workDir, message string) git.GitOpResult {
	return git.Commit(workDir, message)
}

func (a *App) GitStage(workDir string, paths []string) git.GitOpResult {
	return git.Stage(workDir, paths)
}

func (a *App) GitUnstage(workDir string, paths []string) git.GitOpResult {
	return git.Unstage(workDir, paths)
}

func (a *App) GitStageAll(workDir string) git.GitOpResult {
	return git.StageAll(workDir)
}

func (a *App) GetGitLog(workDir string, limit int, before string) (git.GitLogPage, error) {
	return git.GetLogPage(workDir, limit, before)
}

func (a *App) GetGitDiff(workDir, path string) git.GitDiffResult {
	return git.GetDiff(workDir, path)
}

func (a *App) GetGitCommitDetail(workDir, hash string) git.GitCommitDetail {
	return git.GetCommitDetail(workDir, hash)
}

func (a *App) GetGitBranches(workDir string) ([]git.GitBranch, error) {
	return git.GetBranches(workDir)
}

func (a *App) GitCheckout(workDir, branch string) git.GitOpResult {
	return git.Checkout(workDir, branch)
}

func (a *App) GetGitRemotes(workDir string) ([]git.GitRemote, error) {
	return git.GetRemotes(workDir)
}

func (a *App) KillServer() error {
	port := a.daemonPort()
	if !server.IsServerRunning(port) {
		return nil
	}
	resp, err := a.postJSON("/api/server/kill", nil)
	if err != nil {
		return fmt.Errorf("failed to stop server: %w", err)
	}
	defer resp.Body.Close()
	return checkResponse(resp, "failed to stop server")
}

// Session API Bindings for Frontend
type CreateSessionReq struct {
	ProfileID string   `json:"profileId"`
	Name      string   `json:"name"`
	Command   string   `json:"command"`
	Args      []string `json:"args"`
	WorkDir   string   `json:"workDir"`
	Cols      int      `json:"cols"`
	Rows      int      `json:"rows"`
}

func (a *App) CreateSession(req CreateSessionReq) (map[string]interface{}, error) {
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	// Send HTTP POST to the actual listening 4799 server instance to guarantee Session & WS port alignment!
	resp, err := a.postJSON("/api/sessions", req)
	if err != nil {
		fmt.Printf("[pmux err] CreateSession HTTP failed: %v\n", err)
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("failed to create session: %s", string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		fmt.Printf("[pmux err] Decode session response failed: %v\n", err)
		return nil, err
	}
	return result, nil
}

func (a *App) GetSessions() ([]interface{}, error) {
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	resp, err := a.daemonRequest(http.MethodGet, "/api/sessions", nil)
	if err != nil {
		return []interface{}{}, nil
	}
	defer resp.Body.Close()

	var result []interface{}
	body, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(body, &result)
	return result, nil
}

type SplitPaneReq struct {
	SessionID    string                `json:"sessionId"`
	ParentPaneID string                `json:"parentPaneId"`
	Direction    server.SplitDirection `json:"direction"`
	Command      string                `json:"command"`
	Args         []string              `json:"args"`
	WorkDir      string                `json:"workDir"`
	Cols         int                   `json:"cols"`
	Rows         int                   `json:"rows"`
}

func (a *App) SplitPane(req SplitPaneReq) (map[string]interface{}, error) {
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	resp, err := a.postJSON("/api/sessions/split", req)
	if err != nil {
		return nil, fmt.Errorf("failed to split pane: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("failed to split pane: %s", string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	return result, nil
}

type SwapPaneReq struct {
	SessionID    string `json:"sessionId"`
	PaneID       string `json:"paneId"`
	TargetPaneID string `json:"targetPaneId"`
}

// SwapPane exchanges the layout positions of two panes within a session. The
// pane processes keep running; only their places in the split layout swap.
func (a *App) SwapPane(req SwapPaneReq) error {
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	resp, err := a.postJSON("/api/sessions/swap-pane", req)
	if err != nil {
		return fmt.Errorf("failed to swap pane: %w", err)
	}
	defer resp.Body.Close()
	return checkResponse(resp, "failed to swap pane")
}

func (a *App) CloseSession(sessionID string) error {
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	resp, err := a.postJSON("/api/sessions/close-session", map[string]string{"sessionId": sessionID})
	if err != nil {
		return fmt.Errorf("failed to close session: %w", err)
	}
	defer resp.Body.Close()
	return checkResponse(resp, "failed to close session")
}

func (a *App) ClosePane(sessionID, paneID string) error {
	port := a.daemonPort()
	_ = server.EnsureServerRunning(port)

	resp, err := a.postJSON("/api/sessions/close-pane", map[string]string{
		"sessionId": sessionID,
		"paneId":    paneID,
	})
	if err != nil {
		return fmt.Errorf("failed to close pane: %w", err)
	}
	defer resp.Body.Close()
	return checkResponse(resp, "failed to close pane")
}

func (a *App) SelectFile() (string, error) {
	file, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Executable File",
		Filters: []runtime.FileFilter{
			{DisplayName: "Executables (*.exe;*.cmd;*.bat;*.sh)", Pattern: "*.exe;*.cmd;*.bat;*.sh"},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return "", err
	}
	return file, nil
}

func (a *App) SelectDirectory() (string, error) {
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Working Directory",
	})
	if err != nil {
		return "", err
	}
	return dir, nil
}

// OpenWorkFolder opens the given directory in the OS file manager.
func (a *App) OpenWorkFolder(workDir string) error {
	return opendir.Open(workDir)
}

// GetSSHConfig loads the (DPAPI-encrypted) ssh settings and address book.
func (a *App) GetSSHConfig() (*ssh.Config, error) {
	return ssh.Load()
}

// SaveSSHConfig persists the ssh settings and address book.
func (a *App) SaveSSHConfig(cfg *ssh.Config) error {
	return ssh.Save(cfg)
}

// ExportSSH encrypts the current ssh config with the user-provided password
// and saves it through a file dialog for transfer to another machine.
func (a *App) ExportSSH(password string) error {
	cfg, err := ssh.Load()
	if err != nil {
		return err
	}
	data, err := ssh.Export(cfg, password)
	if err != nil {
		return err
	}

	file, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:           "Export SSH Addresses",
		DefaultFilename: "pmux-ssh-export.pmuxssh",
		Filters: []runtime.FileFilter{
			{DisplayName: "pmux SSH Export (*.pmuxssh)", Pattern: "*.pmuxssh"},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return err
	}
	if file == "" {
		return nil // dialog cancelled
	}
	return os.WriteFile(file, data, 0600)
}

// ImportSSH reads a password-encrypted export file through a file dialog,
// decrypts it with the user-provided password, and replaces the current
// ssh config with the imported data.
func (a *App) ImportSSH(password string) error {
	file, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Import SSH Addresses",
		Filters: []runtime.FileFilter{
			{DisplayName: "pmux SSH Export (*.pmuxssh)", Pattern: "*.pmuxssh"},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return err
	}
	if file == "" {
		return nil // dialog cancelled
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	cfg, err := ssh.Import(data, password)
	if err != nil {
		return err
	}
	return ssh.Save(cfg)
}

func (a *App) QuitApp() {
	if a.ctx != nil {
		runtime.Quit(a.ctx)
	}
}
