package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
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
	if _, err := w.executionProject(ctx, name); err != nil {
		return DocumentWorktree{}, err
	}
	return DocumentWorktree{Root: dir, Prefix: w.prefix}, nil
}
