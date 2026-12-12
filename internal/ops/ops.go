package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/chains"
	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/feature"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/stepwork"
	"github.com/djapy/spec-delivery/internal/vcs"
)

// NotFoundError reports that a named change or feature does not exist in the project.
type NotFoundError struct {
	Kind  string
	Name  string
	Known []string
}

func (e NotFoundError) Error() string {
	msg := e.Kind + " " + strconv.Quote(e.Name) + " не найден"
	if len(e.Known) > 0 {
		msg += ". Есть: " + strings.Join(e.Known, ", ")
	}
	return msg
}

// UsageError reports invalid operation parameters in both the CLI and the protocol.
type UsageError struct{ Msg string }

func (e UsageError) Error() string { return e.Msg }

type rootSelectionError struct{ cause error }

func (e rootSelectionError) Error() string { return "корень проекта: " + e.cause.Error() }

func (e rootSelectionError) Unwrap() error { return e.cause }

// ResolveRoot follows the CLI rules for selecting the project root. If the
// flag is set, it uses that path directly; otherwise it searches upward from
// the working directory.
func ResolveRoot(flag string) (string, error) {
	if flag != "" {
		resolved, err := project.Root(flag)
		if err != nil {
			return "", rootSelectionError{cause: err}
		}
		return resolved, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("рабочий каталог: %w", err)
	}
	resolved, err := project.FindRoot(wd)
	if err != nil {
		return "", rootSelectionError{cause: err}
	}
	return resolved, nil
}

// selectChanges returns all active changes or just the named change. If the
// name is not found, it returns NotFoundError.
func selectChanges(root string, selection ...string) ([]string, error) {
	names, err := project.ChangeNames(root)
	if err != nil {
		return nil, err //nolint:wrapcheck // The project.ReadError message already includes the path.
	}
	if len(selection) == 0 {
		return names, nil
	}
	name := selection[0]
	if !slices.Contains(names, name) {
		return nil, NotFoundError{Kind: "change", Name: name, Known: names}
	}
	return []string{name}, nil
}

type StatusResult struct {
	Root    string
	Changes []model.Change
}

// Status reads the state of active changes and incorporates full check results
// into their readiness verdicts, using the same rules as sdd status.
func Status(ctx context.Context, rootFlag string, selection ...string) (StatusResult, error) {
	root, err := ResolveRoot(rootFlag)
	if err != nil {
		return StatusResult{}, err
	}
	names, err := selectChanges(root, selection...)
	if err != nil {
		return StatusResult{}, err
	}
	dir, err := project.Open(root)
	if err != nil {
		return StatusResult{}, fmt.Errorf("открыть проект: %w", err)
	}
	defer dir.Close()

	fsys := dir.FS()
	cfg, err := checks.Load(fsys)
	if err != nil {
		return StatusResult{}, fmt.Errorf("%w: %w", ErrRead, err)
	}
	changes := make([]model.Change, 0, len(names))
	for _, n := range names {
		c, loadErr := change.Load(fsys, n)
		if loadErr != nil {
			return StatusResult{}, fmt.Errorf("состояние change'а: %w", loadErr)
		}
		changes = append(changes, c)
	}
	if err := applyChecks(ctx, root, cfg, changes); err != nil {
		return StatusResult{}, err
	}
	return StatusResult{Root: root, Changes: changes}, nil
}

var fullChecks = map[checks.State]model.FullCheck{
	checks.StatePassed:    model.FullPassed,
	checks.StateFailed:    model.FullFailed,
	checks.StateInvalid:   model.FullInvalid,
	checks.StateUnchecked: model.FullUnchecked,
}

func applyChecks(ctx context.Context, root string, cfg checks.Config, changes []model.Change) error {
	var full model.FullCheck
	for i := range changes {
		if changes[i].Verdict.Ready != model.ReadyYes {
			continue
		}
		if full == "" {
			got, err := fullCheck(ctx, root, cfg)
			if err != nil {
				return err
			}
			full = got
		}
		changes[i].Verdict = model.WithChecks(changes[i].Verdict, full)
	}
	return nil
}

func fullCheck(ctx context.Context, root string, cfg checks.Config) (model.FullCheck, error) {
	if len(cfg.Set(checks.LevelFull)) == 0 {
		return model.FullMissing, nil
	}
	repo, err := vcs.Open(ctx, root)
	if err != nil {
		return model.FullTreeUnknown, nil
	}
	tree, err := repo.Tree(ctx)
	if err != nil {
		return model.FullTreeUnknown, nil
	}
	ws, err := gate.Open(ctx, root)
	if err != nil {
		return "", fmt.Errorf("открыть состояние: %w", err)
	}
	state, err := ws.Outcome(tree, checks.LevelFull)
	if err != nil {
		return "", fmt.Errorf("прочитать полные проверки: %w", err)
	}
	return fullChecks[state], nil
}

type FeatureResult struct {
	Root     string
	Features []feature.Overview
}

// FeatureStatus reads the overview for one feature or all features, following the CLI rules.
func FeatureStatus(ctx context.Context, rootFlag string, selection ...string) (FeatureResult, error) {
	root, err := ResolveRoot(rootFlag)
	if err != nil {
		return FeatureResult{}, err
	}
	dir, err := project.Open(root)
	if err != nil {
		return FeatureResult{}, fmt.Errorf("открыть проект: %w", err)
	}
	defer dir.Close()

	fsys := dir.FS()
	names, err := feature.Names(fsys)
	if err != nil {
		return FeatureResult{}, fmt.Errorf("список продуктовых задач: %w", err)
	}
	if len(selection) > 0 {
		name := selection[0]
		if !slices.Contains(names, name) {
			return FeatureResult{}, NotFoundError{Kind: "продуктовая задача", Name: name}
		}
		names = []string{name}
	}
	features, readErr := feature.Read(ctx, root, fsys, names)
	result := FeatureResult{Root: root, Features: features}
	if readErr != nil {
		return result, fmt.Errorf("%w: %w", ErrRead, readErr)
	}
	return result, nil
}

type GatesResult struct {
	Root  string
	Views []gate.View
}

type GateReadMode uint8

const (
	GateLive GateReadMode = iota
	GateStored
)

// GateList returns the latest attempt for each step. A selection limits the
// results to one change.
func GateList(ctx context.Context, mode GateReadMode, rootFlag string, selection ...string) (GatesResult, error) {
	ws, err := OpenGate(ctx, rootFlag, selection...)
	if err != nil {
		return GatesResult{}, err
	}
	list := ws.List
	if mode == GateStored {
		list = ws.ListStored
	}
	views, err := list(ctx, selection)
	if err != nil {
		return GatesResult{}, fmt.Errorf("список гейтов: %w", err)
	}
	return GatesResult{Root: ws.Root(), Views: views}, nil
}

// GateShow returns the current attempt for a step.
func GateShow(ctx context.Context, mode GateReadMode, rootFlag, name, step string) (GatesResult, error) {
	ws, err := OpenGate(ctx, rootFlag, name)
	if err != nil {
		return GatesResult{}, err
	}
	show := ws.Show
	if mode == GateStored {
		show = ws.ShowStored
	}
	view, err := show(ctx, name, step)
	if err != nil {
		return GatesResult{}, fmt.Errorf("показать гейт: %w", err)
	}
	return GatesResult{Root: ws.Root(), Views: []gate.View{view}}, nil
}

// RunResult holds a run record for either a step or a chain.
type RunResult struct {
	Root  string
	Step  *gate.RunRecord
	Chain *chains.Record
}

// RunShow reads a run record, looking for a chain run before trying a step run.
func RunShow(ctx context.Context, rootFlag, id string) (RunResult, error) {
	root, err := ResolveRoot(rootFlag)
	if err != nil {
		return RunResult{}, err
	}
	ws, err := gate.Open(ctx, root)
	if err != nil {
		return RunResult{}, fmt.Errorf("открыть состояние: %w", err)
	}
	chain, chainErr := chains.Read(ws, id)
	if chainErr == nil {
		return RunResult{Root: ws.Root(), Chain: &chain}, nil
	}
	if !errors.Is(chainErr, gate.ErrNotChainExecution) {
		return RunResult{}, fmt.Errorf("%w: %w", ErrRead, chainErr)
	}
	record, err := ws.ReadExecution(id)
	if err != nil {
		return RunResult{}, fmt.Errorf("прочитать прогон: %w", err)
	}
	return RunResult{Root: ws.Root(), Step: &record}, nil
}

type RunRequest struct {
	Change  string
	Step    string
	Agent   string
	Model   string
	Timeout time.Duration
}

type RunOutcome struct {
	Root   string
	Result stepwork.Result
}

// Run executes a step when Step is set or applies the change when Step is
// empty. Both paths use the guard and checks and retain the result data.
// Errors retain their original types.
func Run(ctx context.Context, rootFlag string, req RunRequest) (RunOutcome, error) {
	id, err := agents.ParseID(req.Agent)
	if err != nil {
		return RunOutcome{}, UsageError{Msg: err.Error()}
	}
	if req.Timeout <= 0 {
		return RunOutcome{}, UsageError{Msg: "--timeout должен быть положительным"}
	}
	ws, err := OpenGate(ctx, rootFlag, req.Change)
	if err != nil {
		return RunOutcome{}, err
	}
	sdd, err := os.Executable()
	if err != nil {
		return RunOutcome{}, fmt.Errorf("найти исполняемый файл sdd: %w", err)
	}
	executorFor := func(agent agents.ID) agents.Executor {
		return Executor(agent, ws.Root(), sdd)
	}
	stepReq := stepwork.Request{
		Change:      req.Change,
		Step:        req.Step,
		Agent:       id,
		Model:       req.Model,
		Timeout:     req.Timeout,
		Executor:    executorFor(id),
		ExecutorFor: executorFor,
	}
	execute := stepwork.Execute
	if req.Step == "" {
		execute = stepwork.Apply
	}
	result, runErr := execute(ctx, ws, stepReq)
	return RunOutcome{Root: ws.Root(), Result: result}, runErr
}

// Executor selects an agent adapter by ID. Adapters that launch sdd guard
// need the project root and executable path.
func Executor(id agents.ID, root, sdd string) agents.Executor {
	switch id {
	case agents.Codex:
		return agents.CodexExecutor{Root: root, SDD: sdd}
	case agents.Pi:
		return agents.PiExecutor{SDD: sdd}
	case agents.OMP:
		return agents.OMPExecutor{SDD: sdd}
	default:
		return nil
	}
}

// OpenGate validates the project root and any supplied change name, then opens
// the gate state.
func OpenGate(ctx context.Context, rootFlag string, selection ...string) (gate.Workspace, error) {
	root, err := ResolveRoot(rootFlag)
	if err != nil {
		return gate.Workspace{}, err
	}
	if len(selection) > 0 {
		_, selectErr := selectChanges(root, selection...)
		if selectErr != nil {
			return gate.Workspace{}, selectErr
		}
	}
	ws, err := gate.Open(ctx, root)
	if err != nil {
		return gate.Workspace{}, fmt.Errorf("открыть состояние: %w", err)
	}
	return ws, nil
}
