package serve

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/djapy/spec-delivery/internal/ops"
	"github.com/djapy/spec-delivery/internal/project"
)

var errArtifactProject = errors.New(
	"выбранный каталог проекта или openspec/ заменён либо недоступен; требуется новое подключение",
)

// artifactPin is independent of Git: an alias may move while the original
// project is still readable at its physical path.
type artifactPin struct {
	physical string
	project  fs.FileInfo
	openSpec fs.FileInfo
}

func pinArtifacts(root string) artifactPin {
	physical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return artifactPin{}
	}
	dir, err := project.Open(physical)
	if err != nil {
		return artifactPin{}
	}
	defer dir.Close()
	identity, err := dir.Stat(".")
	if err != nil {
		return artifactPin{}
	}
	openSpec, err := dir.Stat(project.OpenSpecDir)
	if err != nil || !openSpec.IsDir() {
		return artifactPin{}
	}
	return artifactPin{physical: physical, project: identity, openSpec: openSpec}
}

func (p artifactPin) open() (*os.Root, error) {
	if p.project == nil {
		return nil, errArtifactProject
	}
	dir, err := project.Open(p.physical)
	if err != nil {
		return nil, errArtifactProject
	}
	identity, rootErr := dir.Stat(".")
	openSpec, specErr := dir.Stat(project.OpenSpecDir)
	if rootErr != nil || specErr != nil || !os.SameFile(p.project, identity) || !os.SameFile(p.openSpec, openSpec) {
		_ = dir.Close()
		return nil, errArtifactProject
	}
	return dir, nil
}

func (p artifactPin) matches(root string) bool {
	if p.project == nil {
		return false
	}
	identity, err := os.Stat(root)
	if err != nil || !os.SameFile(p.project, identity) {
		return false
	}
	openSpec, err := os.Stat(filepath.Join(root, project.OpenSpecDir))
	return err == nil && os.SameFile(p.openSpec, openSpec)
}

func artifactReadError() error { return fmt.Errorf("%w: %w", ops.ErrRead, errArtifactProject) }

func (s *Server) matchesPinnedSource() bool {
	return s.pin.matches(s.pin.physical) && (s.root == s.pin.physical || s.pin.matches(s.root))
}

func (s *Server) observePinnedSource() bool {
	if s.matchesPinnedSource() {
		return true
	}
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	s.scope.lost = true
	return false
}
