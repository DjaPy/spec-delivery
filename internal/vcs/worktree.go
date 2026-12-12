package vcs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	porcelainWorktree = "worktree "
	porcelainBranch   = "branch "
	worktreesDir      = "worktrees"
	gitdirFile        = "gitdir"
	gitFile           = ".git"
	gitdirPrefix      = "gitdir: "
	maxGitFile        = 4 << 10
)

type Worktree struct {
	Path    string
	Branch  string
	Created bool
}

type worktreeEntry struct {
	path   string
	branch string
}

// ChangeWorktree creates the change branch from the main worktree's HEAD once,
// then uses it for subsequent worktrees so work from earlier steps is preserved.
// The base commit must contain the required file for the change to be considered present.
func (r Repo) ChangeWorktree(ctx context.Context, change, dir, required string) (Worktree, error) {
	if err := r.CheckRefName(ctx, change); err != nil {
		return Worktree{}, err
	}
	ref := BranchRef(change)
	wt := Worktree{Path: dir, Branch: Branch(change)}

	trees, err := r.worktrees(ctx)
	if err != nil {
		return Worktree{}, err
	}
	for _, t := range trees {
		if samePath(t.path, dir) {
			return reuse(wt)
		}
		if t.branch == ref {
			return Worktree{}, ErrBranchBusy
		}
	}

	base, err := r.ChangeBase(ctx, change)
	if err != nil {
		return Worktree{}, err
	}
	exists := base == ref
	committed, err := r.HasFile(ctx, base, required)
	if err != nil {
		return Worktree{}, err
	}
	if !committed {
		return Worktree{}, ErrNotCommitted
	}

	args := []string{CmdWorktree, cmdAdd, flagQuiet, dir, wt.Branch}
	if !exists {
		args = []string{CmdWorktree, cmdAdd, flagQuiet, flagBranch, wt.Branch, dir, headRev}
	}
	if _, err := r.output(ctx, nil, args...); err != nil {
		return Worktree{}, err
	}
	wt.Created = true
	return wt, nil
}

func (r Repo) ChangeBase(ctx context.Context, change string) (string, error) {
	ref := BranchRef(change)
	exists, err := r.refExists(ctx, ref)
	if err != nil {
		return empty, err
	}
	if exists {
		return ref, nil
	}
	hasHead, err := r.refExists(ctx, headRev)
	if err != nil {
		return empty, err
	}
	if !hasHead {
		return empty, ErrNoHead
	}
	return headRev, nil
}

// ChangeBaseTree resolves the tree a new worktree will start from.
func (r Repo) ChangeBaseTree(ctx context.Context, change string) (string, error) {
	base, err := r.ChangeBase(ctx, change)
	if err != nil {
		return empty, err
	}
	tree, err := r.resolve(ctx, base+treeSuffix)
	if err != nil {
		return empty, fmt.Errorf("получить исходное дерево %s: %w", change, err)
	}
	return tree, nil
}

// Worktree returns a Repo with explicit GIT_DIR and GIT_WORK_TREE values.
// An agent could rewrite the worktree's .git file and redirect Git to other
// configuration, filters, and ignore rules. Instead, look up the administrative
// directory in the main repository using its gitdir file.
func (r Repo) Worktree(ctx context.Context, dir string) (Repo, error) {
	out, err := r.output(ctx, nil, CmdRevParse, flagPathAbsolute, flagCommonDir)
	if err != nil {
		return Repo{}, err
	}
	admin := filepath.Join(strings.TrimSpace(string(out)), worktreesDir)
	root, err := os.OpenRoot(admin)
	if err != nil {
		return Repo{}, ErrUnlinkedWorktree
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), currentDir)
	if err != nil {
		return Repo{}, fmt.Errorf(worktreeErr, dir, err)
	}
	for _, e := range entries {
		file := filepath.Join(e.Name(), gitdirFile)
		data, readErr := root.ReadFile(file)
		if readErr != nil {
			continue
		}
		gitDir := filepath.Join(admin, e.Name())
		dotGit := strings.TrimSpace(string(data))
		if !filepath.IsAbs(dotGit) {
			dotGit = filepath.Join(gitDir, dotGit)
		}
		if !samePath(filepath.Dir(dotGit), dir) {
			continue
		}
		if _, lostErr := reuse(Worktree{Path: dir}); lostErr != nil {
			return Repo{}, lostErr
		}
		if swapErr := checkGitFile(dir, gitDir); swapErr != nil {
			return Repo{}, swapErr
		}
		wt := Repo{bin: r.bin, dir: dir, env: []string{envGitDir + gitDir, envWorkTree + dir}, config: r.config}
		return wt, nil
	}
	return Repo{}, ErrUnlinkedWorktree
}

func (r Repo) OnBranch(ctx context.Context, branch string) (bool, error) {
	out, err := r.output(ctx, nil, cmdSymbolicRef, flagQuiet, headRev)
	gitErr, ok := errors.AsType[Error](err)
	if ok && gitErr.Stderr == empty {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == branch, nil
}

func checkGitFile(dir, gitDir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf(worktreeErr, dir, err)
	}
	defer root.Close()
	info, err := root.Lstat(gitFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxGitFile {
		return ErrSwappedGit
	}
	data, err := root.ReadFile(gitFile)
	if err != nil {
		return fmt.Errorf(worktreeErr, dir, err)
	}
	line := strings.TrimSpace(string(data))
	target, ok := strings.CutPrefix(line, gitdirPrefix)
	if !ok {
		return ErrSwappedGit
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	if !samePath(target, gitDir) {
		return ErrSwappedGit
	}
	return nil
}

func reuse(wt Worktree) (Worktree, error) {
	_, err := os.Stat(wt.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Worktree{}, ErrLostWorktree
	}
	if err != nil {
		return Worktree{}, fmt.Errorf(worktreeErr, wt.Path, err)
	}
	return wt, nil
}

// With --quiet, a missing ref yields exit code 1 with no output. Other failures are propagated.
func (r Repo) refExists(ctx context.Context, rev string) (bool, error) {
	_, err := r.output(ctx, nil, CmdRevParse, flagVerify, flagQuiet, flagEndOfOptions, rev)
	gitErr, ok := errors.AsType[Error](err)
	if ok && gitErr.Stderr == empty {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r Repo) worktrees(ctx context.Context) ([]worktreeEntry, error) {
	out, err := r.output(ctx, nil, CmdWorktree, cmdList, flagPorcelain, flagZ)
	if err != nil {
		return nil, err
	}
	var (
		trees   []worktreeEntry
		current worktreeEntry
	)
	for _, field := range splitZ(out) {
		switch {
		case field == empty:
			trees = append(trees, current)
			current = worktreeEntry{}
		case strings.HasPrefix(field, porcelainWorktree):
			current.path = strings.TrimPrefix(field, porcelainWorktree)
		case strings.HasPrefix(field, porcelainBranch):
			current.branch = strings.TrimPrefix(field, porcelainBranch)
		}
	}
	if current.path != empty {
		trees = append(trees, current)
	}
	return trees, nil
}
