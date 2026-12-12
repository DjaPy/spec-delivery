package chains

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"time"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/review"
	"github.com/djapy/spec-delivery/internal/stepwork"
)

func (s Service) verify(ctx context.Context, prepared Prepared, settings Settings) error {
	executor := s.executorFor(settings.Agent)
	if executor == nil || settings.Timeout <= 0 {
		return Exit{Code: 15, Reason: "нужен исполнитель и положительное ограничение времени"}
	}
	if err := agents.Verify(ctx, executor, true); err != nil {
		return Exit{Code: 15, Reason: "исполнитель цепочки не готов", Err: err}
	}
	for _, reviewer := range review.Reviewers(prepared.Config.Review, settings.Agent, settings.Model) {
		selected := s.executorFor(reviewer.Agent)
		if selected == nil {
			return Exit{Code: 15, Reason: fmt.Sprintf("проверяющий %s недоступен", reviewer.Direction)}
		}
		verify := selected.Preflight
		if scoped, ok := selected.(agents.ReviewPreflight); ok {
			verify = scoped.PreflightReview
		}
		if err := verify(ctx); err != nil {
			return Exit{Code: 15, Reason: fmt.Sprintf("проверяющий %s не готов", reviewer.Direction), Err: err}
		}
	}
	return nil
}

func (r *session) runLink(ctx context.Context) error {
	if err := r.verifyHead(ctx); err != nil {
		return err
	}
	index := r.record.Cursor
	link := &r.record.Links[index]
	if link.Start == "" {
		if err := r.openLink(ctx, link); err != nil {
			return err
		}
	}
	if !link.ReadyAt.IsZero() && link.ReadyTree == r.record.Tree {
		return r.promoteLink(ctx, index)
	}
	if err := r.writeHandoff(ctx, *link); err != nil {
		return err
	}
	if err := r.capture(ctx); err != nil {
		return err
	}
	r.record.State, r.record.Phase, r.record.Reason, r.record.Code = Running, PhaseLink, "", 0
	r.record.BlockRule = ""
	if err := r.save(); err != nil {
		return err
	}

	scope, err := r.service.ws.ChainLink(r.key, r.record.ID, link.Attempt)
	if err != nil {
		return fmt.Errorf("подготовить попытку звена: %w", err)
	}
	req := r.stepRequest(index)
	for {
		result, err := r.runSection(ctx, scope, req)
		if err != nil {
			return err
		}
		if result.Record.Step == "" {
			return r.commitLink(ctx, index, result)
		}
	}
}

func (r *session) stepRequest(index int) stepwork.Request {
	link := r.record.Links[index]
	reports := make([]string, 0, index)
	for _, row := range r.record.Links[:index] {
		file := project.ArtifactPath(row.Change, change.ReportFile)
		reports = append(reports, file)
	}
	return stepwork.Request{
		Change: link.Change, Agent: r.record.Agent, Model: r.record.Model, Timeout: r.record.Timeout,
		Executor: r.service.executorFor(r.record.Agent), ExecutorFor: r.service.executorFor,
		Autonomous: true, Handoff: link.Handoff, Reports: reports,
	}
}

func (r *session) runSection(ctx context.Context, scope gate.Workspace, req stepwork.Request) (stepwork.Result, error) {
	if err := r.verifyHead(ctx); err != nil {
		return stepwork.Result{}, err
	}
	result, runErr := stepwork.Apply(ctx, scope, req)
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if err := r.capture(finish); err != nil {
		return result, errors.Join(runErr, err)
	}
	if runErr != nil {
		r.record.BlockRule = blockRule(runErr)
		return result, errors.Join(fmt.Errorf("выполнить раздел звена: %w", runErr), r.setStep(result.View, false))
	}
	if result.Record.Step == "" {
		return result, nil
	}
	passed := result.Record.Pending && result.FastState == checks.StatePassed && len(result.View.Attempt.Findings) == 0
	if err := r.setStep(result.View, passed); err != nil {
		return result, err
	}
	if !passed {
		r.record.BlockRule = "fast-or-artifacts"
		return result, fmt.Errorf("шаг %s звена %s не подтвердил готовность", result.Record.Step, req.Change)
	}
	link := r.record.Links[r.record.Cursor]
	return result, r.finishStep(finish, scope, link)
}

func blockRule(err error) string {
	if _, ok := errors.AsType[stepwork.FullFailed](err); ok {
		return "full-checks"
	}
	return "execution-failed"
}

func (r *session) capture(ctx context.Context) error {
	tree, err := r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("сохранить состояние файлов цепочки: %w", err)
	}
	r.record.Tree = tree
	return r.save()
}

func (r *session) openLink(ctx context.Context, link *LinkResult) error {
	initial, err := r.wt.Repo.Untracked(ctx, r.record.Head)
	if err != nil {
		return fmt.Errorf("сохранить исходные файлы звена: %w", err)
	}
	ignored, dirs := r.boundaryRefs(*link)
	if err = r.wt.Repo.SaveUntracked(ctx, ignored, dirs, initial); err != nil {
		return fmt.Errorf("сохранить границу звена: %w", err)
	}
	link.Start = r.record.Head
	return r.save()
}

func (r *session) boundaryRefs(link LinkResult) (ignored, dirs string) {
	prefix := r.service.ws.ChainBoundaryPrefix()
	base := fmt.Sprintf("%s%s/%s/%d/", prefix, r.record.ID, link.Change, link.Attempt)
	return base + "ignored", base + "dirs"
}

func (r *session) writeHandoff(ctx context.Context, link LinkResult) error {
	root, err := project.Open(r.wt.Dir)
	if err != nil {
		return fmt.Errorf("открыть проект цепочки: %w", err)
	}
	defer root.Close()
	file := project.ArtifactPath(link.Change, change.ReportFile)
	data, err := project.ReadFile(root.FS(), file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("прочитать отчёт звена: %w", err)
	}
	heading := fmt.Sprintf("## Исполнение цепочки %s, попытка %d", r.record.ID, link.Attempt)
	if bytes.Contains(data, []byte(heading+"\n")) {
		return nil
	}
	if len(data) == 0 {
		data = []byte("# Report\n")
	}
	data = fmt.Appendf(data, "\n%s\n\nУсловие передачи результата — %s\n", heading, link.Handoff)
	return r.queueReport(ctx, file, data)
}

func (r *session) commitLink(ctx context.Context, index int, result stepwork.Result) error {
	full := result.Record.Full
	if full == nil || full.State != checks.StatePassed || full.Tree != r.record.Tree {
		return errors.New("полные проверки не подтверждают итоговое дерево")
	}
	link := &r.record.Links[index]
	link.ReadyAt, link.ReadyTree = time.Now().UTC().Truncate(time.Second), full.Tree
	if err := r.save(); err != nil {
		return err
	}
	return r.promoteLink(ctx, index)
}

func (r *session) promoteLink(ctx context.Context, index int) error {
	link := r.record.Links[index]
	commit, err := r.wt.Repo.NewCommitAt(
		ctx,
		r.record.Head,
		link.ReadyTree,
		"sdd: результат "+link.Change,
		link.ReadyAt,
	)
	if err != nil {
		return fmt.Errorf("зафиксировать результат звена: %w", err)
	}
	file := path.Join(r.record.Prefix, r.record.Address.Path())
	before, err := r.repo.ReadRegular(ctx, r.record.Head, file)
	if err != nil {
		return fmt.Errorf("прочитать сохранённый план: %w", err)
	}
	after, err := r.repo.ReadRegular(ctx, commit, file)
	if err != nil {
		return fmt.Errorf("прочитать план в результате звена: %w", err)
	}
	if !bytes.Equal(before, after) {
		return errors.New("исполнение изменило план цепочки")
	}
	event := journalEvent{
		Run:     r.record.ID,
		Change:  link.Change,
		Attempt: link.Attempt,
		Event:   eventReady,
		Commit:  commit,
	}
	p := transition{Event: eventReady, Index: index, Result: commit}
	return r.queueTransition(ctx, p, commit, Active, "none", []journalEvent{event})
}

func (r *session) stop(ctx context.Context, failure error) error {
	code := CodeBlocked
	var stopped Exit
	if errors.As(failure, &stopped) {
		code = stopped.Code
	}
	state := Blocked
	if _, ok := errors.AsType[stepwork.Interrupted](failure); ok || ctx.Err() != nil {
		code, state = CodeInterrupted, Interrupted
		r.record.BlockRule = Interrupted
	}
	r.record.State, r.record.Code, r.record.Reason = state, code, failure.Error()
	r.record.Phase = PhaseStopped
	if err := r.save(); err != nil {
		return errors.Join(failure, err)
	}
	if r.canRecordBlock(code) {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := r.writeBlock(finish); err != nil {
			return Exit{Code: code, Reason: r.record.Reason, Err: err}
		}
	}
	return Exit{Code: code, Reason: r.record.Reason}
}

func (r *session) canRecordBlock(code int) bool {
	return slices.Contains([]int{CodeBlocked, CodeInterrupted}, code) &&
		r.record.Cursor < len(r.record.Links) && r.record.Transition == nil &&
		r.record.Head != "" && r.wt.Dir != "" && r.record.Report == nil &&
		(r.record.Step == nil || !r.record.Step.Accept) && r.record.Links[r.record.Cursor].ReadyAt.IsZero()
}

func (r *session) writeBlock(ctx context.Context) error {
	if err := r.verifyHead(ctx); err != nil {
		return err
	}
	p := transition{Event: eventBlocked, Index: r.record.Cursor}
	link := r.record.Links[p.Index]
	rule := r.record.BlockRule
	if rule == "" {
		rule = "execution-failed"
	}
	block := rule + " " + link.Change
	event := journalEvent{
		Run:     r.record.ID,
		Change:  link.Change,
		Attempt: link.Attempt,
		Event:   eventBlocked,
		Commit:  "none",
	}
	return r.queueTransition(ctx, p, r.record.Head, Active, block, []journalEvent{event})
}
