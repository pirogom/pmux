package git

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// statusRules captures the repository settings that affect how worktree files
// are compared against the index.
type statusRules struct {
	ignoreFileMode bool // core.filemode=false (or Windows default): mode-only changes are ignored
	autocrlf       bool // core.autocrlf=true/input: CRLF -> LF before hashing
}

// GetStatus inspects the repository containing workDir and returns the current
// branch plus all changed files (staged and/or unstaged).
//
// This replaces go-git's Worktree.Status(): the upstream implementation hashes
// every tracked file on every call, re-reads the repository config (including
// the global and system gitconfig) for each hashed file, and walks the
// worktree several times. Here the index metadata (size, mtime, mode) is
// trusted like git does (racy-git safe), only files whose metadata differs are
// read and hashed, and the worktree is walked once.
func GetStatus(workDir string) GitStatusResult {
	bundle, err := openRepo(workDir)
	if err != nil {
		if errors.Is(err, ErrNotGitRepo) {
			return GitStatusResult{IsGitRepo: false}
		}
		return GitStatusResult{IsGitRepo: false, Error: err.Error()}
	}

	branch := currentBranch(bundle.repo)
	headHash := ""
	if head, err := bundle.repo.Head(); err == nil {
		headHash = head.Hash().String()
	}

	changes, err := computeStatus(bundle)
	if err != nil {
		return GitStatusResult{IsGitRepo: true, Branch: branch, HeadHash: headHash, Root: bundle.root, Error: err.Error()}
	}

	return GitStatusResult{
		IsGitRepo: true,
		Branch:    branch,
		HeadHash:  headHash,
		Root:      bundle.root,
		Changes:   changes,
	}
}

// computeStatus returns the sorted list of changed files in the worktree.
func computeStatus(bundle *repoBundle) ([]GitChange, error) {
	idx, err := bundle.repo.Storer.Index()
	if err != nil {
		return nil, err
	}
	rules := statusRules{
		ignoreFileMode: isFileModeIgnored(bundle.repo),
		autocrlf:       isAutocrlfEnabled(bundle.repo),
	}

	changes := map[string]*statusEntry{}
	get := func(path string) *statusEntry {
		ch, ok := changes[path]
		if !ok {
			ch = &statusEntry{Path: path}
			changes[path] = ch
		}
		return ch
	}

	// 1. HEAD tree vs index (staged changes).
	headEntries := map[string]treeEntry{}
	if head, err := bundle.repo.Head(); err == nil {
		if commit, err := bundle.repo.CommitObject(head.Hash()); err == nil {
			if tree, err := commit.Tree(); err == nil {
				if err := collectTreeEntries(tree, "", headEntries); err != nil {
					return nil, err
				}
			}
		}
	}

	indexEntries := make(map[string]*index.Entry, len(idx.Entries))
	unmerged := map[string]bool{}
	for _, e := range idx.Entries {
		if e.Stage != 0 {
			unmerged[e.Name] = true
			continue
		}
		indexEntries[e.Name] = e
		he, inHead := headEntries[e.Name]
		if !inHead {
			get(e.Name).Staging = 'A'
		} else if !sameTreeEntry(he, e, rules.ignoreFileMode) {
			get(e.Name).Staging = 'M'
		}
	}
	for path := range headEntries {
		if _, ok := indexEntries[path]; !ok && !unmerged[path] {
			get(path).Staging = 'D'
		}
	}

	// 2. Index vs worktree (unstaged changes).
	submodules := submoduleHashes(bundle, idx)
	listedDirs := map[string]bool{} // directories that contain tracked entries
	listed := map[string]bool{}     // worktree paths that are tracked (index entries)

	for _, e := range idx.Entries {
		if e.Stage != 0 {
			continue
		}
		path := e.Name
		listed[path] = true
		for dir := parentDir(path); dir != "" && !listedDirs[dir]; dir = parentDir(dir) {
			listedDirs[dir] = true
		}

		ch := get(path)
		abs := filepath.Join(bundle.root, filepath.FromSlash(path))
		fi, err := os.Lstat(abs)
		if err != nil {
			if os.IsNotExist(err) {
				ch.Worktree = 'D'
			} else {
				ch.Worktree = 'M'
			}
			continue
		}
		if fi.IsDir() {
			if e.Mode != filemode.Dir {
				// A tracked file was replaced by a directory.
				ch.Worktree = 'D'
			}
			continue
		}

		if e.Mode == filemode.Submodule {
			if cur, ok := submodules[path]; !ok || cur != e.Hash {
				ch.Worktree = 'M'
			}
			continue
		}

		if e.Mode == filemode.Symlink {
			target, err := os.Readlink(abs)
			if err != nil || hashBlob([]byte(target), false) != e.Hash {
				ch.Worktree = 'M'
			}
			continue
		}

		// Regular / executable file: metadata check first, like git.
		if statusMetadataMatches(e, fi, idx.ModTime) {
			continue
		}
		h, ok := hashWorktreeFile(abs, rules.autocrlf)
		if !ok || h != e.Hash {
			ch.Worktree = 'M'
		}
	}

	// 3. Untracked files: walk the worktree once, honouring .gitignore.
	matcher := newIgnoreMatcher(bundle, idx, listedDirs)
	if err := walkUntracked(bundle.root, "", listed, listedDirs, matcher, func(path string) {
		if listed[path] {
			return
		}
		// A path removed from the index (e.g. `git rm --cached`) but still
		// on disk is untracked; the untracked state supersedes the staged
		// delete, matching go-git's historical status output.
		ch := get(path)
		ch.Staging = 0
		ch.Worktree = '?'
	}); err != nil {
		return nil, err
	}

	// 4. Unmerged (conflicted) paths.
	for path := range unmerged {
		get(path).Conflict = true
	}

	// 5. Build the final list with git-style status codes.
	out := make([]GitChange, 0, len(changes))
	for _, ch := range changes {
		code, staged, unstaged := ch.code()
		if code == "" {
			continue
		}
		out = append(out, GitChange{Status: code, Staged: staged, Unstaged: unstaged, Path: ch.Path})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// statusEntry is the internal working state of a single path.
type statusEntry struct {
	Path     string
	Staging  byte // index vs HEAD: ' ', 'A', 'M', 'D'
	Worktree byte // worktree vs index: ' ', 'M', 'D', '?'
	Conflict bool
}

// code renders the git porcelain XY status code and the staged/unstaged flags.
func (e *statusEntry) code() (string, bool, bool) {
	if e.Conflict {
		return "UU", true, true
	}
	x, y := e.Staging, e.Worktree
	if x == 0 {
		x = ' '
	}
	if y == 0 {
		y = ' '
	}
	switch {
	case x == ' ' && y == '?':
		// Untracked files keep the historical go-git convention: neither
		// staged nor unstaged, only Status == "??".
		return "??", false, false
	case x == ' ' && y == ' ':
		return "", false, false
	}
	return strings.TrimSpace(string([]byte{x, y})), x != ' ', y != ' '
}

// sameTreeEntry reports whether a HEAD tree entry and an index entry describe
// the same staged content and mode.
func sameTreeEntry(he treeEntry, e *index.Entry, ignoreFileMode bool) bool {
	if he.hash != e.Hash {
		return false
	}
	if he.mode == e.Mode {
		return true
	}
	return ignoreFileMode && he.mode.IsFile() && e.Mode.IsFile()
}

// treeEntry is the subset of a tree entry needed for status comparison.
type treeEntry struct {
	hash plumbing.Hash
	mode filemode.FileMode
}

// collectTreeEntries flattens a tree into path -> entry.
func collectTreeEntries(tree *object.Tree, prefix string, out map[string]treeEntry) error {
	for _, e := range tree.Entries {
		name := e.Name
		if prefix != "" {
			name = prefix + "/" + e.Name
		}
		if e.Mode == filemode.Dir {
			sub, err := tree.Tree(e.Name)
			if err != nil {
				return err
			}
			if err := collectTreeEntries(sub, name, out); err != nil {
				return err
			}
			continue
		}
		out[name] = treeEntry{hash: e.Hash, mode: e.Mode}
	}
	return nil
}

// statusMetadataMatches mirrors git's "stat dirty" check: when size, mtime and
// mode recorded in the index all match the file on disk (and the entry is not
// subject to the racy-git rule), the content is assumed unchanged.
func statusMetadataMatches(e *index.Entry, fi os.FileInfo, idxModTime time.Time) bool {
	if e.Size != 0 && uint32(fi.Size()) != e.Size {
		return false
	}
	if !e.ModifiedAt.IsZero() && !fi.ModTime().Equal(e.ModifiedAt) {
		return false
	}
	mode, err := filemode.NewFromOSFileMode(fi.Mode())
	if err != nil || (mode != e.Mode && !(mode.IsFile() && e.Mode.IsFile())) {
		return false
	}
	// Racy git: git stores timestamps with one-second resolution, so a file
	// whose mtime falls in the same second as (or after) the index write may
	// have been modified again within that tick. Its content must be hashed.
	if idxModTime.IsZero() || e.ModifiedAt.IsZero() {
		return false
	}
	if !e.ModifiedAt.Truncate(time.Second).Before(idxModTime.Truncate(time.Second)) {
		return false
	}
	return true
}

// hashBlob computes the git blob hash for the given content.
func hashBlob(data []byte, autocrlf bool) plumbing.Hash {
	if autocrlf && isTextContent(data) {
		data = cleanLineEndings(data)
	}
	h := plumbing.NewHasher(plumbing.BlobObject, int64(len(data)))
	_, _ = h.Write(data)
	return h.Sum()
}

// hashWorktreeFile reads a worktree file, applies the autocrlf clean filter
// and returns its blob hash.
func hashWorktreeFile(abs string, autocrlf bool) (plumbing.Hash, bool) {
	f, err := os.Open(abs)
	if err != nil {
		return plumbing.ZeroHash, false
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return plumbing.ZeroHash, false
	}
	return hashBlob(data, autocrlf), true
}

func parentDir(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i <= 0 {
		return ""
	}
	return p[:i]
}

// submoduleHashes returns the current HEAD commit of each submodule.
func submoduleHashes(bundle *repoBundle, idx *index.Index) map[string]plumbing.Hash {
	out := map[string]plumbing.Hash{}
	for _, e := range idx.Entries {
		if e.Mode != filemode.Submodule {
			continue
		}
		sub, err := gogit.PlainOpenWithOptions(filepath.Join(bundle.root, filepath.FromSlash(e.Name)), &gogit.PlainOpenOptions{DetectDotGit: true})
		if err != nil {
			continue
		}
		if head, err := sub.Head(); err == nil {
			out[e.Name] = head.Hash()
		}
	}
	return out
}

// newIgnoreMatcher builds a matcher from .git/info/exclude, every .gitignore
// in the worktree, core.excludesFile and the worktree's Excludes list. All
// reads are done with plain os calls; directories with no tracked entries are
// skipped because an untracked directory is reported as a whole anyway.
func newIgnoreMatcher(bundle *repoBundle, idx *index.Index, listedDirs map[string]bool) gitignore.Matcher {
	var patterns []gitignore.Pattern
	readIgnore := func(abs string, domain []string) {
		data, err := os.ReadFile(abs)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimRight(line, "\r")
			if strings.HasPrefix(line, "#") || len(strings.TrimSpace(line)) == 0 {
				continue
			}
			patterns = append(patterns, gitignore.ParsePattern(line, domain))
		}
	}

	// .git/info/exclude
	if gitDir := gitDirPath(bundle); gitDir != "" {
		readIgnore(filepath.Join(gitDir, "info", "exclude"), nil)
	}

	// .gitignore files in directories that contain tracked files.
	root := bundle.root
	dirs := map[string]bool{"": true}
	for d := range listedDirs {
		dirs[d] = true
	}
	sorted := make([]string, 0, len(dirs))
	for d := range dirs {
		sorted = append(sorted, d)
	}
	sort.Slice(sorted, func(i, j int) bool {
		di, dj := strings.Count(sorted[i], "/"), strings.Count(sorted[j], "/")
		if di != dj {
			return di < dj
		}
		return sorted[i] < sorted[j]
	})
	for _, d := range sorted {
		abs := root
		var domain []string
		if d != "" {
			domain = strings.Split(d, "/")
			abs = filepath.Join(root, filepath.FromSlash(d))
		}
		readIgnore(filepath.Join(abs, ".gitignore"), domain)
	}

	if len(bundle.worktree.Excludes) > 0 {
		patterns = append(patterns, bundle.worktree.Excludes...)
	}
	return gitignore.NewMatcher(patterns)
}

// gitDirPath returns the absolute path of the repository's .git directory.
func gitDirPath(bundle *repoBundle) string {
	if fs := bundle.worktree.Filesystem; fs != nil {
		if r, ok := fs.(interface{ Root() string }); ok {
			if dir := filepath.Join(r.Root(), ".git"); dirExists(dir) {
				return dir
			}
		}
	}
	dir := filepath.Join(bundle.root, ".git")
	if dirExists(dir) {
		return dir
	}
	return ""
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// walkUntracked recursively visits the worktree and calls fn for every file
// that is not tracked and not ignored. Directories with no tracked entries
// are still walked so untracked files inside them are listed individually.
func walkUntracked(root, rel string, listed, listedDirs map[string]bool, matcher gitignore.Matcher, fn func(string)) error {
	absDir := root
	if rel != "" {
		absDir = filepath.Join(root, filepath.FromSlash(rel))
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, de := range entries {
		name := de.Name()
		if name == ".git" {
			continue
		}
		child := name
		if rel != "" {
			child = rel + "/" + name
		}
		isDir := de.IsDir()
		if matcher != nil && matcher.Match(strings.Split(child, "/"), isDir) {
			continue
		}
		if isDir {
			if err := walkUntracked(root, child, listed, listedDirs, matcher, fn); err != nil {
				return err
			}
			continue
		}
		if listed[child] {
			continue
		}
		fn(child)
	}
	return nil
}
