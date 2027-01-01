package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Workspaces.
//
// A "workspace" is just a directory where the agent reads/writes files and runs commands.
// This state used to be split across two places, and only one was actually ever set:
//
//	ChatService.workdir  -- cwd of the chat page, initially os.Getwd();
//	                        the frontend never called SetWorkDir, so it always
//	                        stayed in the app install directory
//	CrewService.repoRoot -- cwd for crews; the settings page changes it
//
// The result was that the two ran in different directories: picking a project in
// settings made crews run in the project, while the chat page still edited files in
// the install directory. This is the "agent is working in the wrong area" bug users saw.
//
// Now there is one concept: WorkspaceService owns the current directory and notifies
// both services on switch. Recently used directories are recorded for quick jumps.

// workspaceSettingsFile is the persistence file name for recent workspaces.
//
// Kept separate from crew.json: that is legacy crew config, while this is
// "the workspace of all agents", a broader concept that more places will read later.
const workspaceSettingsFile = "workspaces.json"

// defaultWorkspacePath is the default workspace directory used when the user has not chosen one.
//
// Placed under workspace/ in the app config directory: always writable, no need for the user
// to pick a directory first, and it never writes .anser or Crew artifacts into the app install
// directory. Tests/debugging can override it with ANSER_WORKSPACE_DIR.
func defaultWorkspacePath() string {
	if override := strings.TrimSpace(os.Getenv("ANSER_WORKSPACE_DIR")); override != "" {
		if abs, err := filepath.Abs(override); err == nil {
			return abs
		}
		return override
	}
	if runningUnderTest() {
		return filepath.Join(os.TempDir(), "anser-default-workspace")
	}
	return filepath.Join(configDir(), "workspace")
}

// ensureDefaultWorkspace guarantees that the default workspace directory exists and returns its absolute path.
func ensureDefaultWorkspace() string {
	dir := defaultWorkspacePath()
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	if abs == "" {
		return ""
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		// If the config directory cannot be created, fall back to the system temp directory so Crew can still be built.
		alt := filepath.Join(os.TempDir(), "anser-default-workspace")
		if os.MkdirAll(alt, 0o755) == nil {
			return alt
		}
		return abs
	}
	return abs
}

// defaultInitialWorkspace returns the initial working directory at service startup: prefer the
// default workspace, and in extreme cases fall back to the process startup directory.
func defaultInitialWorkspace() string {
	if dir := ensureDefaultWorkspace(); dir != "" {
		return dir
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return ""
}

// workspaceItemName gives a workspace its display name in the switcher; the default workspace has an explicit name.
func workspaceItemName(p string) string {
	if normalizePath(p) == normalizePath(ensureDefaultWorkspace()) {
		return "默认工作区"
	}
	return workspaceName(p)
}

// WorkspaceItem is an entry in the switcher.
type WorkspaceItem struct {
	// Path is the absolute path.
	Path string `json:"path"`
	// Name is the display name, taken from the last path segment.
	//
	// Do not use the full path as the title: the sidebar is only 240px wide, and a path like
	// D:\AAA_Dev\anser\frontend\src fills the whole row, making it impossible to tell
	// which project it is. The full path lives in the title attribute for hover.
	Name string `json:"name"`
	// Current marks this as the current workspace.
	Current bool `json:"current,omitempty"`
	// Missing means the directory no longer exists (deleted or moved).
	//
	// Still list it instead of silently dropping it: users would wonder "where did the project
	// I just used go?". Showing it greyed out and unselectable is easier to explain than vanishing.
	Missing bool `json:"missing,omitempty"`
}

// WorkspaceService manages the agent's working directory.
type WorkspaceService struct {
	mu sync.Mutex
	// current is the absolute path of the current workspace.
	current string
	// recent is recently used directories, newest first.
	//
	// Capped at 8: the switcher is a short quick-jump list, not a file manager.
	// Too many entries make users search the list, which is slower than picking again.
	recent []string

	// chat / crew are the real consumers of the workspace; both must update together on switch.
	chat *ChatService
	crew *CrewService
}

// maxRecentWorkspaces is the cap on the recent list.
const maxRecentWorkspaces = 8

// NewWorkspaceService creates the service and aligns both consumers to the same directory.
//
// Prefer the persisted current workspace; otherwise fall back to the crew's repoRoot
// (which reads crew.json itself), and finally the process startup directory.
func NewWorkspaceService(chat *ChatService, crew *CrewService) *WorkspaceService {
	w := &WorkspaceService{chat: chat, crew: crew}

	st := loadWorkspaceSettings()
	w.recent = st.Recent

	current := st.Current
	// The persisted directory may no longer exist -- in that case do not use it directly,
	// or the first chat turn fails because cwd does not exist. Fall back in order to the
	// project directory remembered by crew, the most recently used existing directory, and
	// finally the always-existing default workspace.
	if !isDir(current) {
		current = crew.repoRoot
	}
	if !isDir(current) {
		for _, p := range st.Recent {
			if isDir(p) {
				current = p
				break
			}
		}
	}
	if !isDir(current) {
		current = ensureDefaultWorkspace()
	}
	if current == "" {
		current = defaultInitialWorkspace()
	}

	w.current = current
	w.remember(current)

	// Align both consumers to the same directory.
	//
	// Errors are ignored here: NewWorkspaceService is called at startup, and a bad
	// directory must not prevent the app from starting -- the user can pick again in the UI.
	if current != "" && isDir(current) {
		_ = chat.SetWorkDir(current)
		_ = crew.SetWorkDir(current)
	}

	w.save()
	return w
}

// Current returns the current workspace path.
func (w *WorkspaceService) Current() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.current
}

// WorkspaceGitInfo describes the current Git state of the active workspace.
type WorkspaceGitInfo struct {
	IsGit        bool   `json:"isGit"`
	Branch       string `json:"branch,omitempty"`
	Detached     bool   `json:"detached,omitempty"`
	Dirty        bool   `json:"dirty,omitempty"`
	ChangedFiles int    `json:"changedFiles,omitempty"`
}

// WorkspaceGitBranch is one local branch in the active workspace.
type WorkspaceGitBranch struct {
	Name    string `json:"name"`
	Current bool   `json:"current,omitempty"`
}

// GitBranches lists local branches of the active workspace, most recently committed first.
func (w *WorkspaceService) GitBranches() []WorkspaceGitBranch {
	w.mu.Lock()
	dir := w.current
	w.mu.Unlock()
	return gitBranchesIn(dir)
}

// GitBranchesFor lists local branches of an arbitrary workspace directory
// (for example a canvas workspace frame bound to a path).
func (w *WorkspaceService) GitBranchesFor(dir string) []WorkspaceGitBranch {
	return gitBranchesIn(strings.TrimSpace(dir))
}

func gitBranchesIn(dir string) []WorkspaceGitBranch {
	if !isDir(dir) || !isGitRepo(dir) {
		return []WorkspaceGitBranch{}
	}
	current := ""
	if out, err := gitIn(dir, "symbolic-ref", "--short", "HEAD"); err == nil {
		current = strings.TrimSpace(out)
	}
	out, err := gitIn(dir, "for-each-ref", "--sort=-committerdate", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return []WorkspaceGitBranch{}
	}
	branches := make([]WorkspaceGitBranch, 0)
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		branches = append(branches, WorkspaceGitBranch{Name: name, Current: name == current})
	}
	return branches
}

// CheckoutGitBranch switches the active workspace to an existing local branch.
//
// The name is validated against the branch list first so user input can never be
// parsed as a git option; dirty working trees are left to git's own checkout rules.
func (w *WorkspaceService) CheckoutGitBranch(name string) error {
	w.mu.Lock()
	dir := w.current
	w.mu.Unlock()
	return checkoutGitBranchIn(dir, name)
}

// CheckoutGitBranchFor switches an arbitrary workspace directory to an existing
// local branch (used by canvas workspace frames bound to a path).
func (w *WorkspaceService) CheckoutGitBranchFor(dir string, name string) error {
	return checkoutGitBranchIn(strings.TrimSpace(dir), name)
}

func checkoutGitBranchIn(dir string, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("分支名不能为空")
	}
	if !isDir(dir) {
		return fmt.Errorf("工作目录不存在")
	}
	found := false
	for _, b := range gitBranchesIn(dir) {
		if b.Name == name {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("分支不存在: %s", name)
	}
	out, err := gitIn(dir, "checkout", name)
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("切换分支失败: %s", msg)
	}
	return nil
}

// GitInfo returns the current workspace's Git branch and working tree status.
func (w *WorkspaceService) GitInfo() WorkspaceGitInfo {
	w.mu.Lock()
	dir := w.current
	w.mu.Unlock()
	return workspaceGitInfo(dir)
}

// GitInfoFor returns the Git branch and working tree status for an arbitrary
// workspace directory (for example a canvas workspace frame bound to a path).
func (w *WorkspaceService) GitInfoFor(dir string) WorkspaceGitInfo {
	return workspaceGitInfo(strings.TrimSpace(dir))
}

func workspaceGitInfo(dir string) WorkspaceGitInfo {
	if dir == "" || !isDir(dir) || !isGitRepo(dir) {
		return WorkspaceGitInfo{}
	}
	info := WorkspaceGitInfo{IsGit: true}
	if out, err := gitIn(dir, "symbolic-ref", "--short", "HEAD"); err == nil {
		info.Branch = strings.TrimSpace(out)
	}
	if info.Branch == "" {
		if out, err := gitIn(dir, "rev-parse", "--short", "HEAD"); err == nil {
			info.Branch = strings.TrimSpace(out)
			info.Detached = info.Branch != ""
		}
	}
	if out, err := gitIn(dir, "status", "--porcelain"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if strings.TrimSpace(line) != "" {
				info.ChangedFiles++
			}
		}
		info.Dirty = info.ChangedFiles > 0
	}
	return info
}

// List returns the workspaces to show in the switcher: current + recently used.
//
// Order: current first, the rest by most recent use descending.
func (w *WorkspaceService) List() []WorkspaceItem {
	w.mu.Lock()
	defer w.mu.Unlock()

	out := make([]WorkspaceItem, 0, len(w.recent)+1)
	seen := make(map[string]bool, len(w.recent)+1)

	add := func(p string) {
		key := normalizePath(p)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, WorkspaceItem{
			Path:    p,
			Name:    workspaceItemName(p),
			Current: key == normalizePath(w.current),
			Missing: !isDir(p),
		})
	}

	add(w.current)
	for _, p := range w.recent {
		add(p)
	}
	// The default workspace is always visible, even if it is neither current nor in the recent list.
	if def := ensureDefaultWorkspace(); def != "" {
		add(def)
	}
	return out
}

// Open switches the current workspace.
//
// Updates both chat and crew -- that is the entire reason this service exists.
// Updating only one would bring back the old "two things in different directories" problem.
func (w *WorkspaceService) Open(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("目录不能为空")
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("目录无效: %w", err)
	}
	if !isDir(abs) {
		return fmt.Errorf("目录不存在: %s", abs)
	}

	// Make both consumers accept the directory first, then record it as current.
	//
	// Order matters: if SetWorkDir fails (permissions, in use), we must not switch
	// the current workspace to a directory that cannot be used.
	if err := w.chat.SetWorkDir(abs); err != nil {
		return fmt.Errorf("切换对话目录失败: %w", err)
	}
	if err := w.crew.SetWorkDir(abs); err != nil {
		return fmt.Errorf("切换 crew 目录失败: %w", err)
	}

	w.mu.Lock()
	w.current = abs
	w.rememberLocked(abs)
	w.mu.Unlock()

	w.save()
	return nil
}

// Forget removes a directory from the recent list (without deleting anything on disk).
//
// Used when the user wants to clean up the list. The current workspace cannot be removed --
// that would leave the UI in the contradictory state "current directory is not in the list".
func (w *WorkspaceService) Forget(dir string) {
	key := normalizePath(dir)

	w.mu.Lock()
	defer w.mu.Unlock()

	if key == normalizePath(w.current) {
		return
	}

	kept := w.recent[:0]
	for _, p := range w.recent {
		if normalizePath(p) != key {
			kept = append(kept, p)
		}
	}
	w.recent = kept
	w.saveLocked()
}

// remember inserts a directory at the front of the recent list (deduplicated).
func (w *WorkspaceService) remember(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rememberLocked(dir)
}

func (w *WorkspaceService) rememberLocked(dir string) {
	if dir == "" {
		return
	}
	key := normalizePath(dir)

	// If it already exists, remove it first so it moves back to the front.
	kept := make([]string, 0, len(w.recent)+1)
	for _, p := range w.recent {
		if normalizePath(p) != key {
			kept = append(kept, p)
		}
	}
	w.recent = append([]string{dir}, kept...)
	if len(w.recent) > maxRecentWorkspaces {
		w.recent = w.recent[:maxRecentWorkspaces]
	}
}

// PickDirectory opens the system directory picker at the current workspace and
// returns the selected absolute path. Returns an empty string on cancel.
func (w *WorkspaceService) PickDirectory() (string, error) {
	return w.PickDirectoryAt(w.Current())
}

// PickDirectoryAt opens the system directory picker starting at startDir
// (falling back to the current workspace) and returns the selected path.
// Returns an empty string without error when the user cancels.
//
// Why Go instead of the frontend: browsers have no real "pick a directory" capability;
// the frontend only has <input webkitdirectory>, which is for picking files and cannot
// give a clean absolute path. Only the native Wails dialog yields the path the user wants.
func (w *WorkspaceService) PickDirectoryAt(startDir string) (string, error) {
	if appRef == nil {
		return "", fmt.Errorf("应用未就绪")
	}

	dialog := appRef.Dialog.OpenFile()
	dialog.SetTitle("选择工作区")
	dialog.CanChooseDirectories(true)
	dialog.CanChooseFiles(false)
	dialog.CanCreateDirectories(true)

	dir := strings.TrimSpace(startDir)
	if dir == "" {
		dir = w.Current()
	}
	if dir != "" && isDir(dir) {
		dialog.SetDirectory(dir)
	}

	path, err := dialog.PromptForSingleSelection()
	if err != nil {
		return "", fmt.Errorf("打开目录选择框失败: %w", err)
	}
	return path, nil
}

// workspaceName takes the last path segment as the display name.
func workspaceName(p string) string {
	clean := strings.TrimRight(filepath.ToSlash(p), "/")
	if clean == "" {
		return p
	}
	if i := strings.LastIndex(clean, "/"); i >= 0 && i < len(clean)-1 {
		return clean[i+1:]
	}
	return clean
}

// isDir reports whether the path is an existing directory.
func isDir(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

/* ------------------------------------------------------------------ */
/* Persistence                                                          */
/* ------------------------------------------------------------------ */

type workspaceSettings struct {
	SchemaVersion int      `json:"schemaVersion,omitempty"`
	Current       string   `json:"current,omitempty"`
	Recent        []string `json:"recent,omitempty"`
}

func workspaceSettingsPath() string {
	if runningUnderTest() {
		return ""
	}
	return filepath.Join(configDir(), workspaceSettingsFile)
}

func loadWorkspaceSettings() workspaceSettings {
	p := workspaceSettingsPath()
	if p == "" {
		return workspaceSettings{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return workspaceSettings{}
	}
	var st workspaceSettings
	if err := json.Unmarshal(data, &st); err != nil {
		quarantineCorruptFile(p)
		return workspaceSettings{}
	}
	return st
}

func (w *WorkspaceService) save() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.saveLocked()
}

func (w *WorkspaceService) saveLocked() {
	p := workspaceSettingsPath()
	if p == "" {
		return
	}
	_ = atomicWriteJSON(p, workspaceSettings{
		SchemaVersion: storageSchemaVersion,
		Current:       w.current,
		Recent:        w.recent,
	}, 0o644)
}
