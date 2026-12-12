package observe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/djapy/spec-delivery/internal/vcs"
)

func gitFingerprint(ctx context.Context, repo vcs.Repo) (string, error) {
	if repo.Dir() == "" {
		return "", nil
	}
	h := sha256.New()
	// Internal refs/sdd are not part of the saved gate state: finish can update
	// them before committing the record. Track only local branches and tracking refs.
	for _, prefix := range []string{"refs/heads/", "refs/remotes/"} {
		refs, err := repo.Refs(ctx, prefix)
		if err != nil {
			return "", fmt.Errorf("прочитать ссылки Git: %w", err)
		}
		for _, name := range slices.Sorted(maps.Keys(refs)) {
			fmt.Fprintf(h, "%q:%s\n", name, refs[name])
		}
	}
	if err := hashWorkingCopy(ctx, h, repo); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func worktreeFingerprint(ctx context.Context, repo vcs.Repo, state string) (string, error) {
	if repo.Dir() == "" {
		return "", nil
	}
	dir := filepath.Join(state, "wt")
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("проверить каталог рабочих копий: %w", err)
	case !info.IsDir():
		return "", fmt.Errorf("%s — не обычный каталог рабочих копий", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("прочитать каталог рабочих копий: %w", err)
	}
	h := sha256.New()
	present := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		path := filepath.Join(dir, name)
		wt, err := repo.Worktree(ctx, path)
		switch {
		case errors.Is(err, vcs.ErrUnlinkedWorktree), errors.Is(err, vcs.ErrLostWorktree):
			continue
		case err != nil:
			return "", fmt.Errorf("открыть рабочую копию %q: %w", name, err)
		}
		present = true
		fmt.Fprintf(h, "worktree:%q\n", name)
		if err := hashWorkingCopy(ctx, h, wt); err != nil {
			return "", err
		}
	}
	if !present {
		return "", nil
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashWorkingCopy(ctx context.Context, h hash.Hash, repo vcs.Repo) error {
	view, err := repo.ObserveTree(ctx)
	if err != nil {
		return fmt.Errorf("прочитать состояние Git %q: %w", repo.Dir(), err)
	}
	index := sha256.Sum256(view.Index)
	fmt.Fprintf(h, "head:%q:%q:%x\n", view.Head, view.Branch, index)
	root, err := os.OpenRoot(repo.Dir())
	if err != nil {
		return fmt.Errorf("открыть рабочее дерево %q: %w", repo.Dir(), err)
	}
	defer root.Close()
	slices.Sort(view.Paths)
	paths := slices.Compact(view.Paths)
	for _, name := range paths {
		if err := hashGitPath(ctx, h, root, name); err != nil {
			return err
		}
	}
	return nil
}

func hashGitPath(ctx context.Context, h hash.Hash, root *os.Root, name string) error {
	path := filepath.FromSlash(name)
	if !filepath.IsLocal(path) || filepath.Clean(path) != path {
		return fmt.Errorf("путь Git %q не внутри рабочего дерева", name)
	}
	parts := strings.Split(name, "/")
	parent := ""
	for _, part := range parts[:len(parts)-1] {
		parent = filepath.Join(parent, part)
		info, err := root.Lstat(parent)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return fmt.Errorf("проверить каталог %q: %w", parent, err)
		case !info.IsDir():
			return nil
		}
	}
	return hashFile(ctx, h, root, path)
}
