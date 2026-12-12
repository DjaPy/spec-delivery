package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/vcs"
)

// Observation keeps the path to local records even when Git is unavailable.
type Observation struct {
	Repo vcs.Repo
	ws   Workspace
}

func OpenObservation(ctx context.Context, dir string) (Observation, error) {
	loc, err := locate(ctx, dir)
	if errors.Is(err, vcs.ErrNotRepo) || errors.Is(err, vcs.ErrNoGit) {
		return Observation{ws: Workspace{state: filepath.Join(dir, StateDir)}}, nil
	}
	if err != nil {
		return Observation{}, err
	}
	w := Workspace{repo: loc.repo, state: filepath.Join(loc.repo.Dir(), StateDir)}
	return Observation{Repo: loc.repo, ws: w}, nil
}

func (o Observation) StatePath(ctx context.Context) (string, error) {
	if o.Repo.Dir() != "" {
		if err := o.ws.checkState(ctx); err != nil {
			return "", err
		}
	} else if err := o.ws.checkDirs("."); err != nil {
		return "", err
	}
	return o.ws.state, nil
}

// SavedGates reads the YAML without resolving snapshot refs: finish updates
// the ref before saving the findings and post snapshot to the YAML.
func (o Observation) SavedGates() ([]Gate, error) {
	w := o.ws
	if err := w.checkDirs(gatesDir); err != nil {
		return nil, err
	}
	names, err := w.entries(gatesDir)
	if err != nil {
		return nil, err
	}
	var all []Gate
	for _, name := range names {
		gates, readErr := w.savedGatesOf(name)
		if readErr != nil {
			return nil, readErr
		}
		all = append(all, gates...)
	}
	return all, nil
}

func (w Workspace) savedGatesOf(name string) ([]Gate, error) {
	dir := changeDir(name)
	if err := w.checkDirs(dir); err != nil {
		return nil, err
	}
	steps, err := w.entries(dir)
	if err != nil {
		return nil, err
	}
	root, err := w.openState()
	if err != nil || root == nil {
		return nil, err
	}
	defer root.Close()
	var gates []Gate
	for _, step := range steps {
		if !model.ValidStep(step) {
			continue
		}
		rel := stepDir(name, step)
		if err := w.checkDirs(rel); err != nil {
			return nil, err
		}
		file := filepath.Join(rel, gateFile)
		info, statErr := root.Lstat(file)
		switch {
		case errors.Is(statErr, fs.ErrNotExist):
			continue
		case statErr != nil:
			return nil, fmt.Errorf("проверить запись гейта: %w", statErr)
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("запись гейта %s — не обычный файл", file)
		}
		g, readErr := w.load(name, step)
		if readErr != nil {
			return nil, readErr
		}
		if len(g.Attempts) != 0 {
			gates = append(gates, g)
		}
	}
	return gates, nil
}

func (o Observation) SavedRuns() ([]RunHeader, error) {
	w := o.ws
	if err := w.checkDirs(runsDir); err != nil {
		return nil, err
	}
	root, err := w.openState()
	if err != nil || root == nil {
		return nil, err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), runsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("прочитать записи выполнения: %w", err)
	}
	var runs []RunHeader
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), yamlExt)
		if !ok || !file.Type().IsRegular() || !executionID.MatchString(id) {
			continue
		}
		header, readErr := w.readRunHeader(id)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return nil, readErr
		}
		runs = append(runs, header)
	}
	return runs, nil
}
