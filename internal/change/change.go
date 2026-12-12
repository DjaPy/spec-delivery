package change

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
	taskMD "github.com/djapy/spec-delivery/internal/tasksmd"
)

const (
	TasksFile    = "tasks.md"
	ProposalFile = "proposal.md"
	ReportFile   = "report.md"

	modeHeading = "mode"
)

func Load(fsys fs.FS, name string) (model.Change, error) {
	c := model.Change{Name: name}

	tasksPath := project.ArtifactPath(name, TasksFile)
	tasks, err := project.ReadFile(fsys, tasksPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c, fmt.Errorf("состояние change %s: %w", c.Name, err)
	}
	sections, unclosed := taskMD.Parse(tasks)
	switch {
	case unclosed.Fence > 0:
		c.Verdict = model.Verdict{Ready: model.ReadyUnknown, Reason: model.ReasonUnclosedFence}
	case unclosed.Comment > 0:
		c.Verdict = model.Verdict{Ready: model.ReadyUnknown, Reason: model.ReasonUnclosedComment}
	default:
		c.Sections = sections
		c.Verdict = model.Ready(sections)
	}

	proposalPath := project.ArtifactPath(name, ProposalFile)
	proposal, err := project.ReadFile(fsys, proposalPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.Mode = model.Mode{Reason: model.ReasonModeMissing}
	case err != nil:
		return c, fmt.Errorf("состояние change %s: %w", c.Name, err)
	default:
		// An unclosed block in the proposal does not invalidate the mode; lint reports it.
		at, _ := ParseMode(proposal)
		c.Mode = at.Mode
	}
	return c, nil
}

type ModeAt struct {
	Mode model.Mode
	Line int
}

func ParseMode(data []byte) (ModeAt, mdscan.Unclosed) {
	s := modeScan{at: ModeAt{Mode: model.Mode{Reason: model.ReasonModeMissing}}}
	unclosed := mdscan.Walk(data, func(line mdscan.Line) {
		s = s.step(line)
	})
	return s.at, unclosed
}

type modeScan struct {
	at     ModeAt
	inMode bool
	found  bool
}

func (s modeScan) step(line mdscan.Line) modeScan {
	switch {
	case s.found, line.Fenced, line.Comment:
	case line.Heading != "":
		s.found = s.inMode
		if !s.found && strings.EqualFold(line.Heading, modeHeading) {
			s.inMode = true
			s.at = ModeAt{Mode: model.Mode{Reason: model.ReasonModeUnrecognized}, Line: line.Num}
		}
	case s.inMode && strings.TrimSpace(line.Text) != "":
		s.at, s.found = ModeAt{Mode: classifyMode(line.Text), Line: line.Num}, true
	}
	return s
}

func classifyMode(line string) model.Mode {
	switch word := strings.ToLower(strings.Fields(line)[0]); word {
	case model.ModeAutonomous, model.ModeInteractive:
		return model.Mode{Value: word}
	default:
		return model.Mode{Reason: model.ReasonModeUnrecognized}
	}
}
