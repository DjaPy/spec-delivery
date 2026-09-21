package change

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/djapy/workflow-sdd/internal/mdscan"
	"github.com/djapy/workflow-sdd/internal/model"
	taskMD "github.com/djapy/workflow-sdd/internal/tasksmd"
)

const (
	TasksFile    = "tasks.md"
	ProposalFile = "proposal.md"

	modeHeading = "mode"
)

func Load(dir string) (model.Change, error) {
	c := model.Change{Name: filepath.Base(dir)}

	sections, err := taskMD.ParseFile(filepath.Join(dir, TasksFile))
	switch {
	case errors.Is(err, mdscan.ErrUnclosedFence):
		c.Verdict = model.Verdict{Ready: model.ReadyUnknown, Reason: model.ReasonUnclosedFence}
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return c, fmt.Errorf("состояние change %s: %w", c.Name, err)
	default:
		c.Sections = sections
		c.Verdict = model.Ready(sections)
	}

	c.Mode, err = loadMode(filepath.Join(dir, ProposalFile))
	if err != nil {
		return c, err
	}
	return c, nil
}

func loadMode(path string) (model.Mode, error) {
	f, err := os.Open(path) //nolint:gosec // путь собран из корня и имени change'а, сверенного со списком каталогов
	if errors.Is(err, fs.ErrNotExist) {
		return model.Mode{Reason: model.ReasonModeMissing}, nil
	}
	if err != nil {
		return model.Mode{}, fmt.Errorf("открыть %s: %w", path, err)
	}
	defer f.Close()

	mode, err := parseMode(f)
	if err != nil {
		return model.Mode{}, fmt.Errorf("%s: %w", path, err)
	}
	return mode, nil
}

func parseMode(r io.Reader) (model.Mode, error) {
	mode := model.Mode{Reason: model.ReasonModeMissing}
	inMode := false

	err := mdscan.Walk(r, func(line mdscan.Line) bool {
		if line.Heading != "" {
			if inMode {
				return false
			}
			if strings.EqualFold(line.Heading, modeHeading) {
				inMode = true
				mode = model.Mode{Reason: model.ReasonModeUnrecognized}
			}
			return true
		}
		if !inMode || strings.TrimSpace(line.Text) == "" {
			return true
		}
		mode = classifyMode(line.Text)
		return false
	})
	if err != nil {
		return model.Mode{}, fmt.Errorf("раздел %s: %w", modeHeading, err)
	}
	return mode, nil
}

func classifyMode(line string) model.Mode {
	switch word := strings.ToLower(strings.Fields(line)[0]); word {
	case model.ModeAutonomous, model.ModeInteractive:
		return model.Mode{Value: word}
	default:
		return model.Mode{Reason: model.ReasonModeUnrecognized}
	}
}
