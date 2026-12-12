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

const flagShowToplevel = "--show-toplevel"

type WorktreeLocation struct {
	Main     Repo
	Checkout Repo
}

type checkoutIdentity struct {
	root      string
	gitDir    string
	commonDir string
}

// LocateWorktree identifies the checkout at the selected path and verifies its
// association with the main checkout before returning either physical root.
func (r Repo) LocateWorktree(ctx context.Context) (WorktreeLocation, error) {
	selected, err := r.checkoutIdentity(ctx)
	if err != nil {
		return WorktreeLocation{}, err
	}
	if boundaryErr := checkCheckoutBoundary(r.dir, selected.root); boundaryErr != nil {
		return WorktreeLocation{}, boundaryErr
	}
	mainPath, err := r.MainTree(ctx)
	if err != nil {
		return WorktreeLocation{}, err
	}
	mainDir, err := physicalGitPath(mainPath)
	if err != nil {
		return WorktreeLocation{}, err
	}
	if mainDir == selected.commonDir {
		return WorktreeLocation{}, ErrUnlinkedWorktree
	}
	main := Repo{bin: r.bin, dir: mainDir, config: r.config}
	known, err := main.checkoutIdentity(ctx)
	if err != nil {
		return WorktreeLocation{}, err
	}
	if known.root != mainDir || known.gitDir != known.commonDir || known.commonDir != selected.commonDir {
		return WorktreeLocation{}, ErrUnlinkedWorktree
	}
	main = main.bindCheckout(known.root, known.gitDir)
	checkout, err := main.verifyCheckout(ctx, known, selected)
	if err != nil {
		return WorktreeLocation{}, err
	}
	return WorktreeLocation{Main: main, Checkout: checkout}, nil
}

// Verify a linked checkout from the main repository, not its local Git pointer.
func (r Repo) verifyCheckout(ctx context.Context, main, selected checkoutIdentity) (Repo, error) {
	if selected.root == main.root {
		if selected != main {
			return Repo{}, ErrUnlinkedWorktree
		}
		return r, nil
	}
	linked, err := r.Worktree(ctx, selected.root)
	if err != nil {
		return Repo{}, err
	}
	verified, err := linked.checkoutIdentity(ctx)
	if err != nil {
		return Repo{}, err
	}
	if verified != selected || verified.gitDir == main.gitDir {
		return Repo{}, ErrUnlinkedWorktree
	}
	return linked, nil
}

// CheckBoundary rejects Git discovery below an explicitly bound checkout.
func (r Repo) CheckBoundary(dir string) error {
	return checkCheckoutBoundary(dir, r.dir)
}

func (r Repo) bindCheckout(dir, gitDir string) Repo {
	r.dir = dir
	r.env = []string{envGitDir + gitDir, envWorkTree + dir}
	return r
}

// Git's line-oriented rev-parse output cannot distinguish line breaks in
// paths from record separators. Reject ambiguous output without trimming spaces.
func (r Repo) checkoutIdentity(ctx context.Context) (checkoutIdentity, error) {
	out, err := r.output(ctx, nil, CmdRevParse, flagPathAbsolute, flagShowToplevel, flagAbsGitDir, flagCommonDir)
	if err != nil {
		return checkoutIdentity{}, err
	}
	text, ok := strings.CutSuffix(string(out), lineSep)
	paths := strings.Split(text, lineSep)
	if !ok || len(paths) != 3 {
		return checkoutIdentity{}, ErrUnlinkedWorktree
	}
	for i, raw := range paths {
		path, err := physicalGitPath(raw)
		if err != nil {
			return checkoutIdentity{}, err
		}
		paths[i] = path
	}
	return checkoutIdentity{root: paths[0], gitDir: paths[1], commonDir: paths[2]}, nil
}

// Validate before canonicalizing so an invalid Git path cannot be repaired
// into a different valid location by filepath.Abs or filepath.Clean.
func physicalGitPath(path string) (string, error) {
	if strings.ContainsAny(path, "\r\n\x00") || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return empty, ErrNotRepo
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return empty, fmt.Errorf("разрешить путь Git %q: %w", path, err)
	}
	return resolved, nil
}

// A configured core.worktree may redirect --show-toplevel away from the
// directory whose .git marker Git actually discovered.
func checkCheckoutBoundary(dir, checkout string) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("разрешить выбранный каталог %q: %w", dir, err)
	}
	path, err := filepath.Abs(resolved)
	if err != nil {
		return fmt.Errorf("определить абсолютный путь %q: %w", resolved, err)
	}
	for {
		marker := filepath.Join(path, gitFile)
		_, err := os.Lstat(marker)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("проверить путь Git %q: %w", marker, err)
		}
		if path == checkout && err == nil {
			return nil
		}
		parent := filepath.Dir(path)
		if path == checkout || err == nil || parent == path {
			return ErrUnlinkedWorktree
		}
		path = parent
	}
}
