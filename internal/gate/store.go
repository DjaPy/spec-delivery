package gate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
)

const (
	ignoreFile   = ".gitignore"
	ignoreAll    = "*\n"
	tempPrefix   = ".tmp-"
	tempRandLen  = 8
	stateDirPerm = 0o700
	dirPerm      = 0o755
	filePerm     = 0o644

	writeErr     = "записать %s: %w"
	stateDirErr  = "каталог состояния %s: %w"
	stateLinkErr = "%w: %s"
	corruptErr   = "состояние гейта испорчено: %w"
)

// ensureState creates .sdd/ before anything is written, including the lock file.
// The directory has its own .gitignore, so the project need not list it in its
// .gitignore and the main worktree does not see worktrees in .sdd/wt/. Only the
// owner can access a newly created state directory, which holds local results
// and worktrees.
func (w Workspace) ensureState() error {
	if w.scope.Key != "" {
		root, err := w.scope.openProjectState(true)
		if root != nil {
			_ = root.Close()
		}
		return err
	}
	if err := os.Mkdir(w.state, stateDirPerm); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf(stateDirErr, w.state, err)
	}
	info, err := os.Lstat(w.state)
	if err != nil {
		return fmt.Errorf(stateDirErr, w.state, err)
	}
	if !info.IsDir() {
		return fmt.Errorf(stateLinkErr, ErrStateLink, w.state)
	}
	root, err := os.OpenRoot(w.state)
	if err != nil {
		return fmt.Errorf(stateDirErr, w.state, err)
	}
	defer root.Close()
	return ensureIgnore(root)
}

func ensureIgnore(root *os.Root) error {
	_, err := root.Lstat(ignoreFile)
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf(stateDirErr, root.Name(), err)
	}
	return writeAtomic(root, ignoreFile, []byte(ignoreAll))
}

func (w Workspace) openState() (*os.Root, error) {
	if w.scope.Key != "" {
		root, err := w.scope.openProjectState(false)
		if root == nil || err != nil || w.state == w.scope.StatePath() {
			return root, err
		}
		defer root.Close()
		rel, err := filepath.Rel(w.scope.StatePath(), w.state)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, ErrProjectScope
		}
		return openStatePath(root, rel, false)
	}
	root, err := os.OpenRoot(w.state)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf(stateDirErr, w.state, err)
	}
	return root, nil
}

// Writers must open an already verified namespace rather than follow its absolute path again.
func (w Workspace) requireState() (*os.Root, error) {
	root, err := w.openState()
	if err == nil && root == nil {
		err = fmt.Errorf(stateDirErr, w.state, fs.ErrNotExist)
	}
	return root, err
}

func (w Workspace) load(change, step string) (Gate, error) {
	var g Gate
	file := filepath.Join(stepDir(change, step), gateFile)
	if err := w.readYAML(file, &g); err != nil {
		return Gate{}, err
	}
	if err := checkGate(g); err != nil {
		corrupted := w.corrupt(file, err)
		return Gate{}, corrupted
	}
	g.Change, g.Step = change, step
	return g, nil
}

type gateReader func(context.Context, string, string) (Gate, error)

func (w Workspace) read(ctx context.Context, change, step string) (Gate, error) {
	return w.readWithPost(ctx, change, step, false)
}

func (w Workspace) readStored(ctx context.Context, change, step string) (Gate, error) {
	return w.readWithPost(ctx, change, step, true)
}

func (w Workspace) readWithPost(ctx context.Context, change, step string, storedPost bool) (Gate, error) {
	g, err := w.load(change, step)
	if err != nil || len(g.Attempts) == 0 {
		return g, err
	}
	prefix := w.snapshotPrefix() + change + slash + step + slash
	refs, err := w.repo.Refs(ctx, prefix)
	if err != nil {
		return Gate{}, fmt.Errorf(stepErr, step, change, err)
	}
	for i, a := range g.Attempts {
		resolved, missing := w.withRefs(change, step, a, refs)
		if missing != "" {
			file := filepath.Join(stepDir(change, step), gateFile)
			problem := fmt.Errorf(attemptErr, a.Number, "нет снапшота "+missing)
			corrupted := w.corrupt(file, problem)
			return Gate{}, corrupted
		}
		if storedPost {
			resolved.Post = a.Post
		}
		g.Attempts[i] = resolved
	}
	return g, nil
}

// withRefs resolves post only when the attempt records that it was captured:
// a ref can be left over from an interrupted finish or an earlier gate with
// the same attempt number. If the saved post differs from the ref, finish
// stopped after update-ref and the findings are stale.
func (w Workspace) withRefs(change, step string, a Attempt, refs map[string]string) (resolved Attempt, missing string) {
	kinds := []string{snapPre, snapIgnored, snapDirs}
	if a.Post != "" {
		kinds = append(kinds, snapPost)
	}
	found := make(map[string]string, len(kinds))
	for _, kind := range kinds {
		ref := w.snapshotRef(change, step, a.Number, kind)
		hash, ok := refs[ref]
		if !ok {
			return Attempt{}, ref
		}
		found[kind] = hash
	}
	post := found[snapPost]
	a.stale = a.Post != post
	a.Pre, a.Post = found[snapPre], post
	a.ignored, a.dirs = found[snapIgnored], found[snapDirs]
	return a, ""
}

func (w Workspace) save(g Gate) error {
	file := filepath.Join(stepDir(g.Change, g.Step), gateFile)
	return w.writeYAML(file, g)
}

func (w Workspace) comments(change, step string) ([]Comment, error) {
	var list []Comment
	file := filepath.Join(stepDir(change, step), commentsFile)
	if err := w.readYAML(file, &list); err != nil {
		return nil, err
	}
	if err := checkComments(list); err != nil {
		corrupted := w.corrupt(file, err)
		return nil, corrupted
	}
	return list, nil
}

func (w Workspace) saveComments(change, step string, list []Comment) error {
	file := filepath.Join(stepDir(change, step), commentsFile)
	return w.writeYAML(file, list)
}

// Skip directories with invalid step names: sdd did not create them.
func (w Workspace) gatesOf(ctx context.Context, change string) ([]Gate, error) {
	return w.gatesWith(ctx, change, w.read)
}

func (w Workspace) gatesWith(ctx context.Context, change string, read gateReader) ([]Gate, error) {
	if err := w.checkLinks(change); err != nil {
		return nil, err
	}
	names, err := w.entries(changeDir(change))
	if err != nil {
		return nil, err
	}
	var gates []Gate
	for _, step := range names {
		if !model.ValidStep(step) {
			continue
		}
		if err := w.checkDirs(stepDir(change, step)); err != nil {
			return nil, err
		}
		g, err := read(ctx, change, step)
		if err != nil {
			return nil, err
		}
		if len(g.Attempts) > 0 {
			gates = append(gates, g)
		}
	}
	return gates, nil
}

func (w Workspace) entries(dir string) ([]string, error) {
	root, err := w.openState()
	if err != nil || root == nil {
		return nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf(stateDirErr, dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// readYAML leaves v unchanged if the file is missing. Reads are rooted in
// .sdd/ and size-limited so symlinks cannot escape it and large files cannot
// exhaust memory.
func (w Workspace) readYAML(file string, v any) error {
	err := w.readStateYAML(file, v)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (w Workspace) readStateYAML(file string, v any) error {
	root, err := w.openState()
	if err != nil {
		return err
	}
	if root == nil {
		return fs.ErrNotExist
	}
	defer root.Close()
	data, err := project.ReadFile(root.FS(), filepath.ToSlash(file))
	if errors.Is(err, fs.ErrNotExist) {
		return fs.ErrNotExist
	}
	if err != nil {
		return fmt.Errorf(stateDirErr, w.state, err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		return w.corrupt(file, err)
	}
	return nil
}

func (w Workspace) writeYAML(file string, v any) error {
	data, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Errorf(writeErr, file, err)
	}
	root, err := w.requireState()
	if err != nil {
		return fmt.Errorf(writeErr, file, err)
	}
	defer root.Close()
	return writeAtomic(root, file, data)
}

// Start the message with text, not a path: fang capitalizes the first word
// of an error and would turn the path into “.Sdd/Gates/…”.
func (w Workspace) corrupt(file string, err error) error {
	shown := filepath.Join(StateDir, file)
	readErr := project.ReadError{Path: shown, Reason: err.Error(), Err: err}
	return fmt.Errorf(corruptErr, readErr)
}

// writeAtomic renames a temporary file in the same directory so readers see
// either the old contents or the new contents, never a partial write. Setting
// permissions when the file is created honors the user's umask.
func writeAtomic(root *os.Root, file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := root.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf(writeErr, file, err)
	}
	suffix := make([]byte, tempRandLen)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Errorf(writeErr, file, err)
	}
	tmp := filepath.Join(dir, tempPrefix+hex.EncodeToString(suffix))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePerm)
	if err != nil {
		return fmt.Errorf(writeErr, file, err)
	}
	defer func() { _ = root.Remove(tmp) }()

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf(writeErr, file, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf(writeErr, file, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf(writeErr, file, err)
	}
	if err := root.Rename(tmp, file); err != nil {
		return fmt.Errorf(writeErr, file, err)
	}
	return nil
}
