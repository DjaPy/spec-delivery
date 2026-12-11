package stepwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/execgroup"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/guard"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/review"
	"github.com/djapy/spec-delivery/internal/tasksmd"
	"github.com/djapy/spec-delivery/internal/vcs"
)

func (r execution) repeatReview(
	ctx context.Context, dir gate.ExecutionProject, prepared gate.Prepared, result *Result,
) error {
	commit, err := r.owner.SnapshotFixes(ctx, result.View.Attempt)
	if err != nil {
		return reviewError(ctx, err)
	}
	if err := r.reviewStep(ctx, dir, prepared, result, commit, prepared.Review.ID); err != nil {
		return err
	}
	return r.runFast(ctx, dir, prepared.Config.Fast, result)
}

func (r execution) reviewStep(
	ctx context.Context, dir gate.ExecutionProject, prepared gate.Prepared, result *Result, commit, previous string,
) error {
	record, err := r.collectReview(ctx, dir, prepared, result, commit, previous)
	if err != nil {
		return err
	}
	marks := record.Covered()
	publication := gate.ReviewPublication{Record: record, Marks: marks}
	if err := r.owner.PublishReview(ctx, publication); err != nil {
		return reviewError(ctx, err)
	}
	return nil
}

func (r execution) collectReview(
	ctx context.Context, dir gate.ExecutionProject, prepared gate.Prepared, result *Result, commit, previous string,
) (review.Record, error) {
	if err := r.save(result, gate.PhaseAgent); err != nil {
		return review.Record{}, err
	}
	snapshot, err := dir.Repo.ReviewSnapshot(ctx, commit)
	if err != nil {
		return review.Record{}, reviewError(ctx, err)
	}
	jobDir, err := os.MkdirTemp("", "sdd-review-")
	if err != nil {
		return review.Record{}, Failed{Err: fmt.Errorf("создать каталог проверки: %w", err)}
	}
	defer os.RemoveAll(jobDir)
	tasksFile, err := filepath.Rel(dir.Repo.Dir(), dir.Dir)
	if err != nil {
		return review.Record{}, Failed{Err: fmt.Errorf("определить путь проекта в снимке: %w", err)}
	}
	tasksFile = path.Join(filepath.ToSlash(tasksFile), project.ArtifactPath(r.req.Change, "tasks.md"))
	data, err := dir.Repo.ReadRegular(ctx, commit, tasksFile)
	if err != nil {
		return review.Record{}, reviewError(ctx, err)
	}
	tasks := tasksmd.SectionTasks(data, r.req.Step)
	jobs, err := r.reviewJobs(ctx, jobDir, snapshot, result, prepared, tasksFile, tasks)
	if err != nil {
		return review.Record{}, reviewError(ctx, err)
	}
	record := review.Record{
		ID: result.Record.ID, Change: r.req.Change, Step: r.req.Step, Attempt: result.View.Attempt.Number,
		Base: snapshot.Base, Commit: snapshot.Commit, Tree: snapshot.Tree, Previous: previous,
	}
	evidence := review.Evidence{File: snapshot.Contains}
	for _, task := range tasks {
		if !task.Done() {
			evidence.Tasks = append(evidence.Tasks, task.Line)
		}
	}
	outcomes, runErr := review.Run(ctx, jobs, evidence)
	record.Outcomes = outcomes
	if err := r.workspace.SaveReview(record); err != nil {
		return record, RecordWriteError{Err: err}
	}
	result.Record.Review = true
	return record, reviewOutcome(ctx, record, runErr)
}

func (r execution) reviewJobs(
	ctx context.Context,
	base string,
	snapshot vcs.ReviewSnapshot,
	result *Result,
	prepared gate.Prepared,
	tasksFile string,
	tasks []tasksmd.Task,
) ([3]review.Job, error) {
	var jobs [3]review.Job
	reviewers := review.Reviewers(prepared.Config.Review, r.req.Agent, r.req.Model)
	known, err := r.workspace.ReadChecks(snapshot.Tree, checks.LevelFast)
	if err != nil {
		return jobs, fmt.Errorf("прочитать проверки снимка %s: %w", snapshot.Tree, err)
	}
	if known.State == "" {
		known = prepared.Previous
	}
	for i, reviewer := range reviewers {
		if cancelErr := ctx.Err(); cancelErr != nil {
			return jobs, fmt.Errorf("подготовка проверяющих прервана: %w", cancelErr)
		}
		dir := filepath.Join(base, string(reviewer.Direction))
		launch, launchErr := r.reviewRuntime(dir, snapshot, reviewer, result)
		if launchErr != nil {
			return jobs, fmt.Errorf("подготовить проверку %s: %w", reviewer.Direction, launchErr)
		}
		if writeErr := writeReviewChecks(dir, known); writeErr != nil {
			return jobs, writeErr
		}
		launch.Prompt = reviewPrompt(reviewer.Direction, snapshot, tasksFile, tasks, result.View.Comments)
		jobs[i] = review.Job{Reviewer: reviewer, Executor: r.executor(reviewer.Agent), Input: launch}
	}
	return jobs, nil
}

func (r execution) reviewRuntime(
	dir string, snapshot vcs.ReviewSnapshot, reviewer review.Reviewer, result *Result,
) (agents.Request, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return agents.Request{}, fmt.Errorf("создать каталог проверяющего: %w", err)
	}
	if err := snapshot.Materialize(dir); err != nil {
		return agents.Request{}, fmt.Errorf("распаковать снимок проверки: %w", err)
	}
	contextFile := filepath.Join(dir, "context.json")
	data, err := json.Marshal(guard.Context{
		Schema: guard.Schema, Root: r.workspace.Root(), Worktree: dir, Change: r.req.Change,
		Section: r.req.Step, Attempt: result.View.Attempt.Number, Mode: guard.Interactive, Review: true,
	})
	if err != nil {
		return agents.Request{}, fmt.Errorf("составить описание проверки: %w", err)
	}
	if err := os.WriteFile(contextFile, data, 0o600); err != nil {
		return agents.Request{}, fmt.Errorf("сохранить описание проверки: %w", err)
	}
	return agents.Request{
		Dir:         dir,
		Model:       reviewer.Model,
		ContextFile: contextFile,
		RuntimeDir:  dir,
		Timeout:     r.req.Timeout,
		Review:      true,
	}, nil
}

func writeReviewChecks(dir string, run checks.Run) error {
	var text strings.Builder
	if run.State == "" {
		text.WriteString("Исходы проверок проекта для этого задания неизвестны.\n")
	} else {
		fmt.Fprintf(&text, "Исход %s, дерево %s.\n", run.State, run.Tree)
		for _, check := range run.Checks {
			fmt.Fprintf(&text, "- %q: %s. Вывод: %q\n", check.Name, check.State, check.Tail)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "inputs", "checks.txt"), []byte(text.String()), 0o400); err != nil {
		return fmt.Errorf("записать материалы о проверках: %w", err)
	}
	return nil
}

func reviewPrompt(
	direction review.Direction,
	snapshot vcs.ReviewSnapshot,
	tasksFile string,
	tasks []tasksmd.Task,
	comments []gate.Comment,
) string {
	criteria := map[review.Direction]string{
		review.Spec:  "Сопоставь изменения с требованиями и сценариями OpenSpec.",
		review.Code:  "Проверь корректность реализации, обработку отказов и совместимость.",
		review.Tests: "Проверь, покрывают ли испытания требования и важные отказы.",
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Направление %s. %s\nДерево %s.\n", direction, criteria[direction], snapshot.Tree)
	fmt.Fprintf(&out, "Файлы снимка в project/, сравнение в inputs/change.diff, задания в project/%s.\n", tasksFile)
	out.WriteString("Известные исходы проверок проекта находятся в inputs/checks.txt.\n")
	out.WriteString(
		"Читай материалы и запиши один JSON в result.json. Для находок используй пути от корня снимка без project/.\n",
	)
	out.WriteString(
		`Форма: {"status":"complete","summary":"итог","covered":[],"findings":[{"file":"путь","line":10,"description":"находка","basis":"обоснование"}]}.` + "\n",
	)
	out.WriteString(
		"Используй только номера проверенных пунктов из списка. При отсутствии находок верни пустой список.\n",
	)
	for _, task := range tasks {
		if !task.Done() {
			fmt.Fprintf(&out, "- %d: %q\n", task.Line, task.Text)
		}
	}
	for _, comment := range comments {
		fmt.Fprintf(&out, "Замечание человека к %s:%d: %q\n", comment.File, comment.Line, comment.Text)
	}
	text := out.String()
	return text
}

func reviewError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return Interrupted{Err: context.Cause(ctx)}
	}
	return Failed{Err: err}
}

func reviewOutcome(ctx context.Context, record review.Record, runErr error) error {
	for _, outcome := range record.Outcomes {
		if outcome.State == execgroup.Timeout {
			return Interrupted{Err: fmt.Errorf("%s: %s", outcome.Direction, outcome.Reason)}
		}
	}
	if ctx.Err() != nil {
		return Interrupted{Err: context.Cause(ctx)}
	}
	if runErr != nil {
		return Failed{Err: runErr}
	}
	for _, outcome := range record.Outcomes {
		err := fmt.Errorf("%s: %s", outcome.Direction, outcome.Reason)
		switch outcome.State {
		case execgroup.Interrupted:
			return Interrupted{Err: err}
		case execgroup.Failed:
			return Failed{Err: err}
		}
	}
	if !record.Complete() {
		return Failed{Err: errors.New("сохранены не все заключения проверяющих")}
	}
	return nil
}
