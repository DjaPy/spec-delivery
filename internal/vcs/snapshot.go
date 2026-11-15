package vcs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	treeSuffix   = "^{tree}"
	parentSuffix = "^"
	tempIndexPat = "sdd-index-*"
	tempIndexErr = "временный индекс: %w"
	pathSep      = "/"
	currentDir   = "."
	listSep      = ", "
	ignoreFile   = ".gitignore"
	noCommitYet  = "does not have a commit checked out"

	StatusAdded   = "A"
	statusDeleted = "D"

	rawFields      = 5
	rawStatusField = 4
	gitlinkMode    = "160000"
)

var snapshotIdentity = []string{
	envAuthorName + identityName,
	envAuthorEmail + identityEmail,
	envCommitterName + identityName,
	envCommitterEmail + identityEmail,
}

type FileChange struct {
	Status    string
	Path      string
	submodule bool
}

type DivergedError struct{ Files []string }

func (e DivergedError) Error() string {
	files := strings.Join(e.Files, listSep)
	return "worktree изменился после снапшота: " + files
}

type RulesChangedError struct{ Files []string }

func (e RulesChangedError) Error() string {
	files := strings.Join(e.Files, listSep)
	return "шаг менял правила игнорирования, откат не отличит созданное шагом от прежнего: " + files +
		"; верните worktree к pre вручную"
}

type BlockedError struct{ Files []string }

func (e BlockedError) Error() string {
	files := strings.Join(e.Files, listSep)
	return "пути отката заняты файлами, которых не видят снапшоты (их прячут правила игнорирования): " + files +
		"; уберите их или верните worktree к pre вручную"
}

type Untracked struct {
	EmptyDirs []string
	Ignored   []string
}

func (r Repo) Tree(ctx context.Context) (string, error) {
	var tree string
	err := r.withIndex(ctx, func(env []string) error {
		if _, err := r.output(ctx, env, cmdReadTree, headRev); err != nil {
			return err
		}
		_, err := r.output(ctx, env, cmdAdd, flagAll)
		gitErr, ok := errors.AsType[Error](err)
		if ok && strings.Contains(gitErr.Stderr, noCommitYet) {
			return ErrNestedRepo
		}
		if err != nil {
			return err
		}
		out, err := r.output(ctx, env, cmdWriteTree)
		if err != nil {
			return err
		}
		tree = strings.TrimSpace(string(out))
		return nil
	})
	return tree, err
}

func (r Repo) Snapshot(ctx context.Context, ref, message string) (string, error) {
	tree, err := r.Tree(ctx)
	if err != nil {
		return empty, err
	}
	out, err := r.output(ctx, snapshotIdentity,
		cmdCommitTree, flagNoGPGSign, flagParent, headRev, flagMessage, message, flagEndOfOptions, tree)
	if err != nil {
		return empty, err
	}
	commit := strings.TrimSpace(string(out))
	if _, err := r.output(ctx, nil, cmdUpdateRef, ref, commit); err != nil {
		return empty, err
	}
	return commit, nil
}

func (r Repo) HeadMoved(ctx context.Context, snapshot, branch string) (bool, error) {
	out, err := r.output(ctx, nil, cmdSymbolicRef, flagQuiet, headRev)
	gitErr, ok := errors.AsType[Error](err)
	if ok && gitErr.Stderr == empty {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	current := strings.TrimSpace(string(out))
	if current != branch {
		return true, nil
	}
	head, err := r.resolve(ctx, headRev)
	if err != nil {
		return false, err
	}
	parent, err := r.resolve(ctx, snapshot+parentSuffix)
	if err != nil {
		return false, err
	}
	moved := head != parent
	return moved, nil
}

func (r Repo) Untracked(ctx context.Context, rev string) (Untracked, error) {
	var u Untracked
	err := r.withIndex(ctx, func(env []string) error {
		if _, err := r.output(ctx, env, cmdReadTree, flagEndOfOptions, rev); err != nil {
			return err
		}
		others, err := r.output(ctx, env, cmdLsFiles, flagZ, flagOthers, flagDirectory, flagExcludeStd)
		if err != nil {
			return err
		}
		u.Ignored, err = r.ignored(ctx, env)
		if err != nil {
			return err
		}
		u.EmptyDirs, err = r.expandDirs(splitZ(others), u.Ignored)
		return err
	})
	return u, err
}

func (r Repo) ignored(ctx context.Context, env []string) ([]string, error) {
	out, err := r.output(ctx, env, cmdLsFiles, flagZ, flagOthers, flagIgnored, flagDirectory, flagExcludeStd)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range splitZ(out) {
		name := strings.TrimSuffix(entry, pathSep)
		names = append(names, name)
	}
	return names, nil
}

// Самоигнорирующий .gitignore шага не попадает ни в один снапшот: его выдаёт
// игнорируемая запись, которой не было при pre и в которой он лежит.
func (r Repo) HiddenRules(ctx context.Context, rev string, before []string) ([]string, error) {
	var current []string
	err := r.withIndex(ctx, func(env []string) error {
		if _, err := r.output(ctx, env, cmdReadTree, flagEndOfOptions, rev); err != nil {
			return err
		}
		var listErr error
		current, listErr = r.ignored(ctx, env)
		return listErr
	})
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return nil, fmt.Errorf(worktreeErr, r.dir, err)
	}
	defer root.Close()
	var rules []string
	for _, entry := range current {
		if covered(entry, before) {
			continue
		}
		rule := entry
		if !isIgnoreFile(entry) {
			rule = path.Join(entry, ignoreFile)
			if _, statErr := root.Lstat(filepath.FromSlash(rule)); statErr != nil {
				continue
			}
		}
		if !slices.Contains(rules, rule) {
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

func isIgnoreFile(file string) bool {
	base := path.Base(file)
	return strings.EqualFold(base, ignoreFile)
}

func (r Repo) SaveUntracked(ctx context.Context, ignoredRef, dirsRef string, u Untracked) error {
	if err := r.saveList(ctx, ignoredRef, u.Ignored); err != nil {
		return err
	}
	return r.saveList(ctx, dirsRef, u.EmptyDirs)
}

func (r Repo) saveList(ctx context.Context, ref string, names []string) error {
	data := []byte(strings.Join(names, nul))
	out, err := r.outputIn(ctx, nil, data, cmdHashObject, flagWrite, flagStdin)
	if err != nil {
		return err
	}
	blob := strings.TrimSpace(string(out))
	_, err = r.output(ctx, nil, cmdUpdateRef, ref, blob)
	return err
}

func (r Repo) LoadUntracked(ctx context.Context, ignoredBlob, dirsBlob string) (Untracked, error) {
	ignored, err := r.loadList(ctx, ignoredBlob)
	if err != nil {
		return Untracked{}, err
	}
	dirs, err := r.loadList(ctx, dirsBlob)
	if err != nil {
		return Untracked{}, err
	}
	u := Untracked{Ignored: ignored, EmptyDirs: dirs}
	return u, nil
}

func (r Repo) loadList(ctx context.Context, blob string) ([]string, error) {
	out, err := r.output(ctx, nil, cmdCatFile, flagEndOfOptions, objBlob, blob)
	if err != nil {
		return nil, err
	}
	names := splitZ(out)
	return names, nil
}

func (r Repo) expandDirs(entries, ignored []string) ([]string, error) {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return nil, fmt.Errorf(worktreeErr, r.dir, err)
	}
	defer root.Close()
	var dirs []string
	for _, entry := range entries {
		top, ok := strings.CutSuffix(entry, pathSep)
		if !ok || covered(top, ignored) {
			continue
		}
		err = fs.WalkDir(root.FS(), top, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !d.IsDir() {
				return nil
			}
			if covered(p, ignored) {
				return fs.SkipDir
			}
			dirs = append(dirs, p)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf(worktreeErr, r.dir, err)
		}
	}
	return dirs, nil
}

func covered(file string, entries []string) bool {
	return slices.ContainsFunc(entries, func(e string) bool {
		nested := strings.HasPrefix(file, e+pathSep)
		return file == e || nested
	})
}

func (r Repo) Diverged(ctx context.Context, commit string) ([]string, error) {
	current, err := r.Tree(ctx)
	if err != nil {
		return nil, err
	}
	return r.treeDiff(ctx, commit, current)
}

func (r Repo) treeDiff(ctx context.Context, commit, tree string) ([]string, error) {
	want, err := r.resolve(ctx, commit+treeSuffix)
	if err != nil {
		return nil, err
	}
	if tree == want {
		return nil, nil
	}
	out, err := r.output(ctx, nil, cmdDiffTree, flagRecursive, flagZ, flagNameOnly, flagEndOfOptions, want, tree)
	if err != nil {
		return nil, err
	}
	files := splitZ(out)
	return files, nil
}

func (r Repo) resolve(ctx context.Context, rev string) (string, error) {
	out, err := r.output(ctx, nil, cmdRevParse, flagVerify, flagEndOfOptions, rev)
	if err != nil {
		return empty, err
	}
	hash := strings.TrimSpace(string(out))
	return hash, nil
}

// CommitTree возвращает дерево проверенного хеша коммита для поиска прогонов.
func (r Repo) CommitTree(ctx context.Context, commit string) (string, error) {
	if !ValidHash(commit) {
		return "", fmt.Errorf("неверный хеш коммита: %q", commit)
	}
	tree, err := r.resolve(ctx, commit+treeSuffix)
	if err != nil {
		return "", fmt.Errorf("дерево коммита: %w", err)
	}
	return tree, nil
}

// Изменения от from к to в формате --raw: из него же видно, что путь — подмодуль.
func (r Repo) Changes(ctx context.Context, from, to string) ([]FileChange, error) {
	out, err := r.output(
		ctx,
		nil,
		cmdDiffTree,
		flagRecursive,
		flagZ,
		flagNoRenames,
		flagRaw,
		flagEndOfOptions,
		from,
		to,
	)
	if err != nil {
		return nil, err
	}
	fields := splitZ(out)
	changes := make([]FileChange, 0, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		raw := strings.TrimPrefix(fields[i], colon)
		meta := strings.Fields(raw)
		if len(meta) < rawFields {
			continue
		}
		submodule := meta[0] == gitlinkMode || meta[1] == gitlinkMode
		changes = append(changes, FileChange{Status: meta[rawStatusField], Path: fields[i+1], submodule: submodule})
	}
	return changes, nil
}

type restorePlan struct {
	remove  []string
	restore []string
}

func (r Repo) Restore(ctx context.Context, pre, post string, before Untracked) error {
	current, err := r.Tree(ctx)
	if err != nil {
		return err
	}
	plan, err := r.planChecked(ctx, pre, post, current, before)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return fmt.Errorf(worktreeErr, r.dir, err)
	}
	defer root.Close()
	missing, err := r.Changes(ctx, pre, current)
	if err != nil {
		return err
	}
	blocked := blockedPaths(root, missing, plan.remove)
	if len(blocked) > 0 {
		return BlockedError{Files: blocked}
	}

	for _, file := range plan.remove {
		err = removeWithParents(root, file, before.EmptyDirs)
		if err != nil {
			return err
		}
	}
	err = r.checkout(ctx, pre, plan.restore)
	if err != nil {
		return err
	}

	left, err := r.Diverged(ctx, pre)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		files := strings.Join(left, listSep)
		return fmt.Errorf("откат неполный, расходятся с pre: %s", files)
	}
	return nil
}

func (r Repo) planChecked(ctx context.Context, pre, post, current string, before Untracked) (restorePlan, error) {
	foreign, err := r.foreignChanges(ctx, pre, post, current)
	if err != nil {
		return restorePlan{}, err
	}
	if len(foreign) > 0 {
		return restorePlan{}, DivergedError{Files: foreign}
	}
	changes, err := r.Changes(ctx, pre, post)
	if err != nil {
		return restorePlan{}, err
	}
	plan, err := planRestore(changes, before.Ignored)
	if err != nil {
		return restorePlan{}, err
	}
	hidden, err := r.HiddenRules(ctx, current, before.Ignored)
	if err != nil {
		return restorePlan{}, err
	}
	if len(hidden) > 0 {
		return restorePlan{}, RulesChangedError{Files: hidden}
	}
	return plan, nil
}

func (r Repo) foreignChanges(ctx context.Context, pre, post, current string) ([]string, error) {
	fromPost, err := r.treeDiff(ctx, post, current)
	if err != nil || len(fromPost) == 0 {
		return nil, err
	}
	fromPre, err := r.treeDiff(ctx, pre, current)
	if err != nil {
		return nil, err
	}
	notAtPre := make(map[string]bool, len(fromPre))
	for _, p := range fromPre {
		notAtPre[p] = true
	}
	foreign := slices.DeleteFunc(fromPost, func(p string) bool { return !notAtPre[p] })
	return foreign, nil
}

func planRestore(changes []FileChange, ignored []string) (restorePlan, error) {
	var (
		plan  restorePlan
		rules []string
	)
	for _, c := range changes {
		switch {
		case c.submodule:
			return restorePlan{}, ErrSubmodule
		case isIgnoreFile(c.Path):
			rules = append(rules, c.Path)
		case c.Status == StatusAdded && covered(c.Path, ignored):
			rules = append(rules, c.Path)
		case c.Status == StatusAdded:
			plan.remove = append(plan.remove, c.Path)
		default:
			plan.restore = append(plan.restore, c.Path)
		}
	}
	if len(rules) > 0 {
		return restorePlan{}, RulesChangedError{Files: rules}
	}
	return plan, nil
}

func (r Repo) checkout(ctx context.Context, rev string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	input := []byte(strings.Join(paths, nul) + nul)
	return r.withIndex(ctx, func(env []string) error {
		if _, err := r.output(ctx, env, cmdReadTree, flagEndOfOptions, rev); err != nil {
			return err
		}
		_, err := r.outputIn(ctx, env, input, cmdCheckoutIndex, flagForce, flagZ, flagStdin)
		return err
	})
}

func blockedPaths(root *os.Root, missing []FileChange, remove []string) []string {
	var blocked []string
	for _, c := range missing {
		if c.Status == statusDeleted && occupied(root, c.Path, remove) {
			blocked = append(blocked, c.Path)
		}
	}
	return blocked
}

func occupied(root *os.Root, file string, remove []string) bool {
	info, err := root.Lstat(filepath.FromSlash(file))
	if err != nil {
		return blockedParent(root, file, remove)
	}
	if !info.IsDir() {
		return true
	}
	found := false
	walkErr := fs.WalkDir(root.FS(), file, func(p string, d fs.DirEntry, err error) error {
		if err != nil || (!d.IsDir() && !slices.Contains(remove, p)) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found || walkErr != nil
}

func blockedParent(root *os.Root, file string, remove []string) bool {
	for dir := path.Dir(file); dir != currentDir; dir = path.Dir(dir) {
		info, err := root.Lstat(filepath.FromSlash(dir))
		if err != nil {
			continue
		}
		isDir := info.IsDir()
		removed := slices.Contains(remove, dir)
		return !isDir && !removed
	}
	return false
}

func removeWithParents(root *os.Root, file string, keep []string) error {
	name := filepath.FromSlash(file)
	if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("удалить созданный шагом %s: %w", file, err)
	}
	for dir := path.Dir(file); dir != currentDir; dir = path.Dir(dir) {
		if slices.Contains(keep, dir) || root.Remove(filepath.FromSlash(dir)) != nil {
			break
		}
	}
	return nil
}

func (r Repo) gitDir(ctx context.Context) (string, error) {
	out, err := r.output(ctx, nil, cmdRevParse, flagAbsGitDir)
	if err != nil {
		return empty, err
	}
	dir := strings.TrimSpace(string(out))
	return dir, nil
}

func (r Repo) withIndex(ctx context.Context, fn func(env []string) error) error {
	gitDir, err := r.gitDir(ctx)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(gitDir, tempIndexPat)
	if err != nil {
		return fmt.Errorf(tempIndexErr, err)
	}
	index := f.Name()
	if err := f.Close(); err != nil {
		return fmt.Errorf(tempIndexErr, err)
	}
	if err := os.Remove(index); err != nil {
		return fmt.Errorf(tempIndexErr, err)
	}
	defer os.Remove(index)

	env := []string{envIndexFile + index}
	return fn(env)
}
