package gate

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	runsDir   = "runs"
	checksDir = "checks"
	yamlExt   = ".yaml"

	runCorruptErr = "запись прогона испорчена: %w"
	badTreeErr    = "SHA дерева %q — не hex-хеш"
)

var recordedStates = []checks.State{checks.StatePassed, checks.StateFailed, checks.StateInvalid}

func runFile(tree string, level checks.Level) string {
	return filepath.Join(runsDir, checksDir, tree, string(level)+yamlExt)
}

// SaveRun replaces the record for the same tree and check set, so only the
// latest run counts.
func (w Workspace) SaveRun(run checks.Run) error {
	if w.chain != nil {
		w.state = w.chain.commonState
	}
	if !vcs.ValidHash(run.Tree) {
		return fmt.Errorf(badTreeErr, run.Tree)
	}
	if err := w.ensureState(); err != nil {
		return err
	}
	file := runFile(run.Tree, run.Level)
	return w.writeYAML(file, run)
}

// Outcome returns the recorded result for a tree and check set, or unchecked
// if there is no record. If the contents do not match the record's path, the
// record is corrupt: a planted file could otherwise impersonate another run.
func (w Workspace) Outcome(tree string, level checks.Level) (checks.State, error) {
	run, err := w.ReadChecks(tree, level)
	if err != nil {
		return "", err
	}
	if run.State == "" {
		return checks.StateUnchecked, nil
	}
	return run.State, nil
}

func (w Workspace) ReadChecks(tree string, level checks.Level) (checks.Run, error) {
	if w.chain != nil {
		w.state = w.chain.commonState
	}
	if !vcs.ValidHash(tree) {
		return checks.Run{}, fmt.Errorf(badTreeErr, tree)
	}
	root, err := w.openState()
	if err != nil {
		return checks.Run{}, err
	}
	if root == nil {
		return checks.Run{}, nil
	}
	defer root.Close()

	file := runFile(tree, level)
	data, err := project.ReadFile(root.FS(), filepath.ToSlash(file))
	if errors.Is(err, fs.ErrNotExist) {
		return checks.Run{}, nil
	}
	if err != nil {
		return checks.Run{}, fmt.Errorf(stateDirErr, w.state, err)
	}
	var run checks.Run
	if err := yaml.Unmarshal(data, &run); err != nil {
		return checks.Run{}, w.corruptRun(file, "не разбирается как YAML")
	}
	switch {
	case run.Tree != tree || run.Level != level:
		return checks.Run{}, w.corruptRun(file, "дерево или набор записи не совпадают с её местом")
	case !slices.Contains(recordedStates, run.State):
		return checks.Run{}, w.corruptRun(file, fmt.Sprintf("неизвестный итог %q", run.State))
	case !validRun(run):
		return checks.Run{}, w.corruptRun(file, "поля или итог прогона противоречивы")
	}
	return run, nil
}

func validRun(run checks.Run) bool {
	if !vcs.ValidHash(run.TreeAfter) || run.Started.IsZero() || run.Finished.IsZero() ||
		run.Finished.Before(run.Started) || len(run.Checks) == 0 {
		return false
	}
	failed := false
	for _, result := range run.Checks {
		if !validResult(result) {
			return false
		}
		if result.State != checks.StatePassed {
			failed = true
		}
	}
	if run.Tree != run.TreeAfter {
		return run.State == checks.StateInvalid
	}
	if failed {
		return run.State == checks.StateFailed
	}
	return run.State == checks.StatePassed
}

// A check result must be consistent with the possible outcomes of the runner.
func validResult(result checks.Result) bool {
	if result.Name == "" || result.Run == "" || result.Duration < 0 {
		return false
	}
	switch result.State {
	case checks.StatePassed:
		return result.Exited && result.Exit == 0
	case checks.StateFailed:
		return !result.Exited || result.Exit != 0
	case checks.StateTimeout, checks.StateError:
		return !result.Exited
	default:
		return false
	}
}

func (w Workspace) corruptRun(file, reason string) error {
	shown := filepath.Join(StateDir, file)
	readErr := project.ReadError{Path: shown, Reason: reason}
	return fmt.Errorf(runCorruptErr, readErr)
}
