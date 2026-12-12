package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/djapy/spec-delivery/internal/vcs"
)

const projectsDir = "projects-v2"

var ErrProjectScope = PreflightError{"не удалось подтвердить принадлежность проекта рабочей копии Git"}

// ProjectScope identifies one project inside a repository, independent of the checkout in use.
type ProjectScope struct {
	RepoRoot    string
	ProjectPath string
	Key         string
}

type location struct {
	repo     vcs.Repo
	checkout vcs.Repo
	scope    ProjectScope
}

// Checkout exposes the Git worktree that contains the selected project.
func (w Workspace) Checkout() vcs.Repo { return w.checkout }

// GitIdentity lets long-lived readers reject a replacement repository at the same path.
func (s ProjectScope) GitIdentity() (os.FileInfo, error) {
	info, err := os.Lstat(filepath.Join(s.RepoRoot, gitDirName))
	if err != nil {
		return nil, fmt.Errorf("проверить принадлежность каталога Git: %w", err)
	}
	if !info.IsDir() {
		return nil, ErrProjectScope
	}
	return info, nil
}

func (s ProjectScope) prefix() string {
	if s.ProjectPath == currentDir {
		return ""
	}
	return s.ProjectPath + slash
}

func locate(ctx context.Context, dir string) (location, error) {
	input, err := filepath.Abs(dir)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	physical, err := filepath.EvalSymlinks(input)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	checkout, err := locateCheckout(ctx, input, physical)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	checkoutRoot := checkout.Checkout.Dir()
	if aliasErr := checkProjectAliases(ctx, input, checkoutRoot); aliasErr != nil {
		return location{}, fmt.Errorf(openErr, dir, aliasErr)
	}
	projectPath, err := canonicalProjectPath(checkoutRoot, physical)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	digest := sha256.Sum256([]byte(projectPath))
	key := hex.EncodeToString(digest[:])
	managed, ok := insideWorktree(physical)
	if ok {
		if managed.key != "" && managed.key != key {
			return location{}, fmt.Errorf(openErr, dir, ErrProjectScope)
		}
		if err := checkManagedBranch(ctx, checkout.Checkout, managed); err != nil {
			return location{}, fmt.Errorf(openErr, dir, err)
		}
	}
	scope := ProjectScope{RepoRoot: checkout.Main.Dir(), ProjectPath: projectPath, Key: key}
	return location{repo: checkout.Main, checkout: checkout.Checkout, scope: scope}, nil
}

func locateCheckout(ctx context.Context, input, physical string) (vcs.WorktreeLocation, error) {
	raw, anchored := insideWorktree(input)
	owned, managed := insideWorktree(physical)
	if anchored && (!managed || raw.key != owned.key || !sameDirectory(raw.tree, owned.tree)) {
		return vcs.WorktreeLocation{}, ErrForeignWorktree
	}
	if managed {
		loc, err := locateManaged(ctx, owned)
		if err != nil {
			return vcs.WorktreeLocation{}, err
		}
		if err := loc.Checkout.CheckBoundary(physical); err != nil {
			return vcs.WorktreeLocation{}, fmt.Errorf("сверить границу управляемой рабочей копии: %w", err)
		}
		return loc, nil
	}
	repo, err := vcs.Open(ctx, physical)
	if err != nil {
		return vcs.WorktreeLocation{}, fmt.Errorf("открыть Git: %w", err)
	}
	loc, err := repo.LocateWorktree(ctx)
	if err != nil {
		return vcs.WorktreeLocation{}, fmt.Errorf("подтвердить рабочую копию: %w", err)
	}
	return loc, nil
}

func locateManaged(ctx context.Context, owned ownedPath) (vcs.WorktreeLocation, error) {
	info, err := os.Lstat(filepath.Join(owned.main, gitDirName))
	if err != nil || !info.IsDir() {
		return vcs.WorktreeLocation{}, ErrForeignWorktree
	}
	repo, err := vcs.Open(ctx, owned.main)
	if err != nil {
		return vcs.WorktreeLocation{}, fmt.Errorf("открыть основной Git: %w", err)
	}
	primary, err := repo.LocateWorktree(ctx)
	if err != nil {
		return vcs.WorktreeLocation{}, fmt.Errorf("подтвердить основную рабочую копию: %w", err)
	}
	if !sameDirectory(owned.main, primary.Main.Dir()) {
		return vcs.WorktreeLocation{}, ErrForeignWorktree
	}
	checkout, err := primary.Main.Worktree(ctx, owned.tree)
	if errors.Is(err, vcs.ErrUnlinkedWorktree) {
		return vcs.WorktreeLocation{}, ErrForeignWorktree
	}
	if err != nil {
		return vcs.WorktreeLocation{}, fmt.Errorf("подтвердить управляемую рабочую копию: %w", err)
	}
	return vcs.WorktreeLocation{Main: primary.Main, Checkout: checkout}, nil
}

func checkManagedBranch(ctx context.Context, repo vcs.Repo, owned ownedPath) error {
	name := filepath.Base(owned.tree)
	scoped := repo.WithProject(owned.key)
	branch := scoped.ChangeBranchRef(name)
	if key, ok := strings.CutPrefix(name, ".chain-"); ok && owned.key != "" && vcs.ValidHash(key) {
		branch = scoped.ChainBranch(key)
	}
	matches, err := repo.OnBranch(ctx, branch)
	if err != nil {
		return fmt.Errorf("сверить ветку управляемой рабочей копии: %w", err)
	}
	if !matches {
		return fmt.Errorf("%w: ожидается %s", ErrHeadMoved, branch)
	}
	return nil
}

type ownedPath struct {
	main string
	tree string
	key  string
}

func insideWorktree(dir string) (ownedPath, bool) {
	var owned ownedPath
	for d := dir; ; d = filepath.Dir(d) {
		parent := filepath.Dir(d)
		if isNamedDirectory(parent, worktreeDir) {
			state := filepath.Dir(parent)
			projects := filepath.Dir(state)
			container := filepath.Dir(projects)
			switch {
			case isNamedDirectory(state, StateDir):
				owned = ownedPath{main: projects, tree: d}
			case isNamedDirectory(projects, projectsDir) && isNamedDirectory(container, StateDir):
				owned = ownedPath{main: filepath.Dir(container), tree: d, key: filepath.Base(state)}
			}
		}
		if parent == d {
			return owned, owned.tree != ""
		}
	}
}

func isNamedDirectory(dir, name string) bool {
	base := filepath.Base(dir)
	return base == name || (strings.EqualFold(base, name) && sameDirectory(filepath.Join(filepath.Dir(dir), name), dir))
}

// Check symlink aliases originating inside a checkout before accepting the resolved target.
func checkProjectAliases(ctx context.Context, input, checkout string) error {
	for current := input; ; current = filepath.Dir(current) {
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("проверить путь %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		source, err := locateAliasSource(ctx, parent)
		if err != nil {
			return err
		}
		if source != "" && !sameDirectory(source, checkout) {
			return ErrProjectScope
		}
	}
}

func locateAliasSource(ctx context.Context, parent string) (string, error) {
	physical, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", fmt.Errorf("проверить путь %s: %w", parent, err)
	}
	source, err := locateCheckout(ctx, parent, physical)
	if errors.Is(err, vcs.ErrNotRepo) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return source.Checkout.Dir(), nil
}

// Compare filesystem identities so aliases cannot create separate project keys.
func sameDirectory(a, b string) bool {
	left, err := os.Stat(a)
	if err != nil || !left.IsDir() {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && right.IsDir() && os.SameFile(left, right)
}

func canonicalProjectPath(checkout, project string) (string, error) {
	var names []string
	for dir := project; !sameDirectory(checkout, dir); dir = filepath.Dir(dir) {
		parent := filepath.Dir(dir)
		if dir == parent {
			return "", ErrProjectScope
		}
		name, err := realDirectoryName(parent, dir)
		if err != nil {
			return "", err
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return currentDir, nil
	}
	slices.Reverse(names)
	return strings.Join(names, slash), nil
}

func realDirectoryName(parent, dir string) (string, error) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return "", fmt.Errorf("прочитать каталог %s: %w", parent, err)
	}
	name := filepath.Base(dir)
	for _, entry := range entries {
		if entry.Name() == name && entry.IsDir() {
			return name, nil
		}
	}
	for _, entry := range entries {
		if entry.IsDir() && sameDirectory(filepath.Join(parent, entry.Name()), dir) {
			return entry.Name(), nil
		}
	}
	return "", ErrProjectScope
}
