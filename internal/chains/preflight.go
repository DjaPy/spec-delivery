package chains

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/feature"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/lint"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/tasksmd"
	"github.com/djapy/spec-delivery/internal/vcs"
)

type Prepared struct {
	Plan   Plan
	Repo   vcs.Repo
	Prefix string
	Base   string
	Config checks.Config
}

type baseReader struct {
	repo   vcs.Repo
	prefix string
	base   string
}

func (r baseReader) read(ctx context.Context, file string) ([]byte, error) {
	data, err := r.repo.ReadRegular(ctx, r.base, path.Join(r.prefix, file))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s отсутствует на Base: %w", file, err)
	}
	if err != nil {
		return nil, project.ReadError{Path: file, Reason: "невозможно прочитать файл на Base", Err: err}
	}
	if len(data) > 4<<20 {
		return nil, project.ReadError{Path: file, Reason: "файл на Base больше 4 МБ"}
	}
	return data, nil
}

func (r baseReader) names(ctx context.Context, dir, kind string) ([]string, error) {
	names, err := r.repo.TreeNames(ctx, r.base, path.Join(r.prefix, dir), kind)
	if err != nil {
		return nil, project.ReadError{Path: dir, Reason: "невозможно прочитать каталог на Base", Err: err}
	}
	return names, nil
}

func Prepare(ctx context.Context, root string, addr Address) (Prepared, error) {
	dir, err := project.Open(root)
	if err != nil {
		return Prepared{}, fmt.Errorf("открыть проект: %w", err)
	}
	defer dir.Close()
	data, err := project.ReadFile(dir.FS(), addr.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return Prepared{}, Exit{Code: 12, Reason: "цепочка " + addr.String() + " не найдена"}
	}
	if err != nil {
		return Prepared{}, fmt.Errorf("прочитать план цепочки: %w", err)
	}
	plan, err := ParsePlan(addr, data)
	if err != nil {
		return Prepared{}, err
	}
	repo, err := vcs.Open(ctx, root)
	if err != nil {
		return Prepared{}, fmt.Errorf("открыть Git для цепочки: %w", err)
	}
	prefix, err := repo.Prefix(ctx)
	if err != nil {
		return Prepared{}, fmt.Errorf("найти путь проекта в Git: %w", err)
	}
	base, err := repo.ResolveCommit(ctx, plan.Base)
	if err != nil {
		return Prepared{}, fmt.Errorf("проверить исходный коммит: %w", err)
	}
	main, err := repo.MainTree(ctx)
	if err != nil {
		return Prepared{}, fmt.Errorf("найти основную рабочую копию: %w", err)
	}
	return prepareBase(ctx, baseReader{repo: repo.At(main), prefix: prefix, base: base}, plan)
}

func prepareBase(ctx context.Context, reader baseReader, current Plan) (Prepared, error) {
	data, err := reader.read(ctx, current.Address.Path())
	if err != nil {
		return Prepared{}, err
	}
	plan, err := ParsePlan(current.Address, data)
	if err != nil {
		return Prepared{}, err
	}
	if !samePlan(plan, current) {
		return Prepared{}, PlanError{Path: plan.Address.Path(), Reason: "план отличается от сохранённого на Base"}
	}
	if planErr := checkPlanLinks(ctx, reader, plan); planErr != nil {
		return Prepared{}, planErr
	}
	data, err = reader.read(ctx, checks.ConfigFile)
	if err != nil {
		return Prepared{}, err
	}
	cfg, err := checks.Parse(data)
	if err != nil {
		return Prepared{}, fmt.Errorf("настройки проверок цепочки: %w", err)
	}
	if len(cfg.Fast) == 0 || len(cfg.Full) == 0 {
		return Prepared{}, PlanError{Path: checks.ConfigFile, Reason: "нужны быстрые и полные проверки"}
	}
	return Prepared{Plan: plan, Repo: reader.repo, Prefix: reader.prefix, Base: reader.base, Config: cfg}, nil
}

func samePlan(a, b Plan) bool {
	if a.Base != b.Base || a.Coordination != b.Coordination || len(a.Links) != len(b.Links) {
		return false
	}
	for i, x := range a.Links {
		y := b.Links[i]
		if x.Change != y.Change || x.Handoff != y.Handoff {
			return false
		}
	}
	return true
}

func checkPlanLinks(ctx context.Context, reader baseReader, plan Plan) error {
	dir := path.Join("features", plan.Address.Feature)
	contextData, err := reader.read(ctx, path.Join(dir, "context.md"))
	if err != nil {
		return err
	}
	if !feature.HasContext(string(contextData)) {
		return PlanError{Path: path.Join(dir, "context.md"), Reason: "нет общей постановки"}
	}
	file := path.Join(dir, "tasks.md")
	data, err := reader.read(ctx, file)
	if err != nil {
		return err
	}
	rows, issues := feature.ParseRegistry(data, file)
	if len(issues) > 0 {
		return PlanError{Path: file, Line: issues[0].Line, Reason: issues[0].Message}
	}
	registry := make(map[string]feature.Row, len(rows))
	for _, row := range rows {
		if _, exists := registry[row.Change]; exists {
			return PlanError{Path: file, Line: row.Line, Reason: "повтор изменения " + row.Change}
		}
		registry[row.Change] = row
	}
	order := make(map[string]int, len(plan.Links))
	for i, link := range plan.Links {
		order[link.Change] = i
	}
	for i, link := range plan.Links {
		if linkErr := checkLink(ctx, reader, plan, link, registry, order, i); linkErr != nil {
			return linkErr
		}
	}
	return nil
}

func checkLink(
	ctx context.Context, reader baseReader, plan Plan, link Link, registry map[string]feature.Row,
	order map[string]int, ordinal int,
) error {
	file := plan.Address.Path()
	row, ok := registry[link.Change]
	if !ok {
		return PlanError{Path: file, Line: link.Line, Reason: "в реестре нет изменения " + link.Change}
	}
	for _, dep := range row.Dependencies {
		pos, inside := order[dep]
		if inside && pos >= ordinal {
			return PlanError{Path: file, Line: link.Line, Reason: "зависимость должна идти раньше: " + dep}
		}
		if !inside {
			if err := checkDependency(ctx, reader, dep); err != nil {
				return fmt.Errorf("%s:%d: %w", file, link.Line, err)
			}
		}
	}
	return checkDocuments(ctx, reader, link.Change)
}

func checkDocuments(ctx context.Context, reader baseReader, name string) error {
	var tasks, proposal []byte
	var unreadable error
	findings := lint.Strict(lint.CheckFiles(name, func(file string) ([]byte, error) {
		data, err := reader.read(ctx, file)
		if _, bad := errors.AsType[project.ReadError](err); bad && unreadable == nil {
			unreadable = err
		}
		switch path.Base(file) {
		case change.TasksFile:
			tasks = data
		case change.ProposalFile:
			proposal = data
		}
		return data, err
	}))
	if unreadable != nil {
		return unreadable
	}
	if len(findings) > 0 {
		f := findings[0]
		return PlanError{Path: f.File, Line: f.Line, Reason: f.Message}
	}
	grooming := feature.CheckQuestions(tasks)
	if grooming.Value != model.ReadyYes {
		return PlanError{Path: project.ArtifactPath(name, change.TasksFile), Reason: grooming.Reason}
	}
	mode, _ := change.ParseMode(proposal)
	if mode.Mode.Value != model.ModeAutonomous {
		return PlanError{Path: project.ArtifactPath(name, change.ProposalFile), Line: mode.Line,
			Reason: "для звена требуется режим autonomous"}
	}
	return nil
}

func checkDependency(ctx context.Context, reader baseReader, name string) error {
	state, err := chainDependency(ctx, reader, name)
	if err != nil {
		return err
	}
	switch state {
	case dependencyAccepted:
		return nil
	case dependencyUnknown:
		archived, archiveErr := archivedDependency(ctx, reader, name)
		if archiveErr != nil || archived {
			return archiveErr
		}
		active, activeErr := completedDependency(ctx, reader, path.Join(project.OpenSpecDir, project.ChangesDir, name))
		if activeErr != nil || active {
			return activeErr
		}
	}
	return fmt.Errorf("зависимость %q не подтверждена на Base", name)
}

func archivedDependency(ctx context.Context, reader baseReader, name string) (bool, error) {
	dir := path.Join(project.OpenSpecDir, project.ChangesDir, project.ArchiveDir)
	names, err := reader.names(ctx, dir, "tree")
	if err != nil {
		return false, err
	}
	match := ""
	for _, folder := range names {
		if feature.ArchiveChangeName(folder) != name {
			continue
		}
		if match != "" {
			return false, fmt.Errorf("для зависимости %q найдено несколько архивов", name)
		}
		match = folder
	}
	if match == "" {
		return false, nil
	}
	return completedDependency(ctx, reader, path.Join(dir, match))
}

func completedDependency(ctx context.Context, reader baseReader, dir string) (bool, error) {
	file := path.Join(dir, change.ReportFile)
	data, err := reader.read(ctx, file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	report, problem := gate.ReadAcceptedReport(data)
	if problem.Line > 0 {
		return false, PlanError{Path: file, Line: problem.Line, Reason: problem.Message}
	}
	tasks, err := reader.read(ctx, path.Join(dir, change.TasksFile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sections, _ := tasksmd.Parse(tasks)
	if report.Count == 0 || model.Ready(sections).Ready != model.ReadyYes {
		return false, nil
	}
	accepted := make(map[string]bool, len(report.Steps))
	for _, step := range report.Steps {
		accepted[step.Step] = true
	}
	for _, section := range sections {
		step := model.StepID(section.Kind, section.Number)
		if step != "" && section.Total > 0 && !accepted[step] {
			return false, nil
		}
	}
	return true, nil
}

type dependencyState uint8

const (
	dependencyUnknown dependencyState = iota
	dependencyUnaccepted
	dependencyAccepted
)

func chainDependency(ctx context.Context, reader baseReader, name string) (dependencyState, error) {
	features, err := reader.names(ctx, "features", "tree")
	if err != nil {
		return dependencyUnknown, err
	}
	state := dependencyUnknown
	for _, featureName := range features {
		dir := path.Join("features", featureName, "chains")
		files, err := reader.names(ctx, dir, "blob")
		if err != nil {
			return dependencyUnknown, err
		}
		for _, file := range files {
			chainName, markdown := strings.CutSuffix(file, ".md")
			if !markdown {
				continue
			}
			found, err := dependencyInChain(ctx, reader, Address{Feature: featureName, Name: chainName}, name)
			if err != nil || found == dependencyAccepted {
				return found, err
			}
			state = max(state, found)
		}
	}
	return state, nil
}

func dependencyInChain(ctx context.Context, reader baseReader, addr Address, name string) (dependencyState, error) {
	data, err := reader.read(ctx, addr.Path())
	if err != nil {
		return dependencyUnknown, err
	}
	plan, err := ParsePlan(addr, data)
	if err != nil {
		return dependencyUnknown, err
	}
	for i := len(plan.Log) - 1; i >= 0; i-- {
		fields := strings.Fields(plan.Log[i])
		if len(fields) != 5 || fields[1] != name || !executionID.MatchString(fields[0]) {
			continue
		}
		attempt, err := strconv.Atoi(fields[2])
		if err != nil || attempt < 1 {
			continue
		}
		if fields[3] != eventAccepted {
			return dependencyUnaccepted, nil
		}
		accepted, err := reader.repo.IsAncestor(ctx, fields[4], reader.base)
		if err != nil {
			return dependencyUnknown, fmt.Errorf("сверить принятый коммит зависимости: %w", err)
		}
		if accepted {
			return dependencyAccepted, nil
		}
		return dependencyUnaccepted, nil
	}
	return dependencyUnknown, nil
}
