package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/djapy/spec-delivery/internal/vcs"
)

type DocumentWorktree struct {
	Root   string
	Prefix string
}

// DocumentWorktree verifies that Git recognizes the worktree before documents are read.
func (w Workspace) DocumentWorktree(ctx context.Context, name string) (DocumentWorktree, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, '/') {
		return DocumentWorktree{}, errors.New("неверное имя изменения")
	}
	if err := w.checkDirs(worktreeDir); err != nil {
		return DocumentWorktree{}, err
	}
	dir := w.worktreePath(name)
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return DocumentWorktree{}, nil
	case err != nil:
		return DocumentWorktree{}, fmt.Errorf("проверить рабочую копию %q: %w", name, err)
	case !info.IsDir():
		return DocumentWorktree{}, ErrStateLink
	}
	repo, err := w.worktreeRepo(ctx, name)
	if err != nil {
		return DocumentWorktree{}, err
	}
	branch := vcs.BranchRef(name)
	matches, err := repo.OnBranch(ctx, branch)
	if err != nil {
		return DocumentWorktree{}, fmt.Errorf("сверить ветку рабочей копии %q: %w", name, err)
	}
	if !matches {
		return DocumentWorktree{}, fmt.Errorf("рабочая копия %q открыта вне ветки %q", dir, vcs.Branch(name))
	}
	return DocumentWorktree{Root: dir, Prefix: w.prefix}, nil
}
