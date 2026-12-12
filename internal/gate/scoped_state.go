package gate

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/djapy/spec-delivery/internal/project"
)

const scopeMarker = "project-path"

func (s ProjectScope) StatePath() string {
	return filepath.Join(s.RepoRoot, StateDir, projectsDir, s.Key)
}

// Verify every namespace component before opening it relative to its parent.
func openStateDir(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, stateDirPerm); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("создать каталог состояния %s: %w", name, err)
		}
	}
	info, err := parent.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !create:
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("проверить каталог состояния %s: %w", name, err)
	case !info.IsDir():
		return nil, fmt.Errorf(stateLinkErr, ErrStateLink, name)
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, fmt.Errorf("открыть каталог состояния %s: %w", name, err)
	}
	opened, err := dir.Stat(currentDir)
	if err != nil || !os.SameFile(info, opened) {
		_ = dir.Close()
		return nil, fmt.Errorf(stateLinkErr, ErrStateLink, name)
	}
	return dir, nil
}

// Check intermediates too: a link staying inside os.Root can still alias a different record.
func openStatePath(parent *os.Root, rel string, create bool) (*os.Root, error) {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || rel == currentDir {
		return nil, ErrProjectScope
	}
	name, rest, more := strings.Cut(rel, string(filepath.Separator))
	dir, err := openStateDir(parent, name, create)
	if err != nil || dir == nil || !more {
		return dir, err
	}
	defer dir.Close()
	return openStatePath(dir, rest, create)
}

func (s ProjectScope) openProjectState(create bool) (*os.Root, error) {
	main, err := os.OpenRoot(s.RepoRoot)
	if err != nil {
		return nil, fmt.Errorf(stateDirErr, s.RepoRoot, err)
	}
	defer main.Close()
	state, err := openStateDir(main, StateDir, create)
	if err != nil || state == nil {
		return nil, err
	}
	defer state.Close()
	if create {
		if ignoreErr := ensureIgnore(state); ignoreErr != nil {
			return nil, ignoreErr
		}
	}
	projects, err := openStateDir(state, projectsDir, create)
	if err != nil || projects == nil {
		return nil, err
	}
	defer projects.Close()
	return s.openNamespace(projects, create)
}

func (s ProjectScope) openNamespace(projects *os.Root, create bool) (*os.Root, error) {
	dir, err := openStateDir(projects, s.Key, false)
	if err != nil {
		return nil, err
	}
	if dir == nil && create {
		if publishErr := s.publishNamespace(projects); publishErr != nil {
			return nil, publishErr
		}
		dir, err = openStateDir(projects, s.Key, false)
		if err == nil && dir == nil {
			err = ErrProjectScope
		}
	}
	if err != nil || dir == nil {
		return nil, err
	}
	if markerErr := s.checkMarker(dir); markerErr != nil {
		_ = dir.Close()
		return nil, markerErr
	}
	return dir, nil
}

func (s ProjectScope) checkMarker(dir *os.Root) error {
	info, err := dir.Lstat(scopeMarker)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("проверить принадлежность каталога состояния %s: %w", s.StatePath(), ErrProjectScope)
	}
	data, err := project.ReadFile(dir.FS(), scopeMarker)
	if err != nil || string(data) != s.ProjectPath+"\n" {
		return fmt.Errorf("проверить принадлежность каталога состояния %s: %w", s.StatePath(), ErrProjectScope)
	}
	return nil
}

// Publish the marker with the directory so concurrent opens never see an unmarked new namespace.
func (s ProjectScope) publishNamespace(projects *os.Root) error {
	name := tempPrefix + rand.Text()
	if err := projects.Mkdir(name, stateDirPerm); err != nil {
		return fmt.Errorf(stateDirErr, projects.Name(), err)
	}
	defer func() {
		_ = projects.Remove(filepath.Join(name, scopeMarker))
		_ = projects.Remove(name)
	}()
	dir, err := openStateDir(projects, name, false)
	if err != nil {
		return err
	}
	if dir == nil {
		return ErrProjectScope
	}
	defer dir.Close()
	if err := writeAtomic(dir, scopeMarker, []byte(s.ProjectPath+"\n")); err != nil {
		return err
	}
	if err := projects.Rename(name, s.Key); err != nil {
		if _, statErr := projects.Lstat(s.Key); statErr != nil {
			return fmt.Errorf(stateDirErr, s.StatePath(), err)
		}
	}
	return nil
}
