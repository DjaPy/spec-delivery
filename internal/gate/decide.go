package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	lineBreak = "\n"
	space     = ' '
)

// ExpectedVersion — версия гейта, которую клиент показал человеку. Нулевое
// значение не отключает проверку: RPC всегда передаёт попытку и post.
type ExpectedVersion struct {
	Attempt int
	Post    string
}

// ErrConflict — действие пришло по устаревшей версии гейта: после показа
// изменились попытка, post-снимок или состояние. Клиент перечитывает гейт.
var ErrConflict = errors.New("гейт изменился после показа: перечитайте состояние")

var decisions = []State{StateAccepted, StateRolledBack, StateRefined}

func validDecision(state State, kind Refine) bool {
	if !slices.Contains(decisions, state) {
		return false
	}
	if state != StateRefined {
		return kind == ""
	}
	return slices.Contains(refineKinds, kind)
}

// Без ожидаемой версии сохраняются прежние ошибки CLI; с версией любое
// расхождение с показанным гейтом — ErrConflict, чтобы клиент перечитал его.
func matchAttempt(a Attempt, expected *ExpectedVersion) error {
	if expected == nil {
		if a.State != StatePending {
			return ErrNotPending
		}
		return nil
	}
	if a.State != StatePending || a.stale || a.Number != expected.Attempt || a.Post != expected.Post {
		return ErrConflict
	}
	return nil
}

func (w Workspace) beginDecision(ctx context.Context, name, step string, expected *ExpectedVersion) (func(), error) {
	if expected == nil {
		return w.beginStep(ctx, name, step)
	}
	return w.beginStepWithLock(ctx, name, step, func(change string) (func(), error) {
		return w.waitDecisionLock(ctx, change)
	})
}

// Ждём только освобождения замка: после конкурирующей записи версию надо
// перечитать под блокировкой, не повторяя само действие.
func (w Workspace) waitDecisionLock(ctx context.Context, name string) (func(), error) {
	const retryInterval = 20 * time.Millisecond
	ticker := time.NewTicker(retryInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("ожидание блокировки гейта: %w", err)
		}
		unlock, err := w.lock(name)
		if !errors.Is(err, ErrBusy) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("ожидание блокировки гейта: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// Решение принимается только по тому, что показал гейт: если worktree успели
// поменять после finish, ни отчёт, ни откат не трогают чужую правку.
func (w Workspace) Decide(ctx context.Context, name, step string, state State, kind Refine) (View, error) {
	return w.DecideWithReason(ctx, name, step, state, kind, "")
}

func (w Workspace) DecideWithReason(
	ctx context.Context,
	name, step string,
	state State,
	kind Refine,
	reason string,
) (View, error) {
	return w.decide(ctx, name, step, nil, state, kind, reason)
}

// DecideExpected применяет решение только к показанной версии гейта: если
// попытка, post-снимок или состояние успели измениться, возвращается ErrConflict.
func (w Workspace) DecideExpected(
	ctx context.Context,
	name, step string,
	expected ExpectedVersion,
	state State,
	kind Refine,
	reason string,
) (View, error) {
	return w.decide(ctx, name, step, &expected, state, kind, reason)
}

func (w Workspace) decide(
	ctx context.Context,
	name, step string,
	expected *ExpectedVersion,
	state State,
	kind Refine,
	reason string,
) (View, error) {
	if !validDecision(state, kind) {
		return View{}, ErrBadDecision
	}
	if reason != "" &&
		(state != StateAccepted || strings.TrimSpace(reason) == "" || strings.ContainsAny(reason, "\r\n")) {
		return View{}, UsageError{"причина должна быть непустой строкой для accept"}
	}
	unlock, err := w.beginDecision(ctx, name, step, expected)
	if err != nil {
		return View{}, err
	}
	defer unlock()

	g, err := w.read(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	attempt, ok := g.Current()
	if !ok {
		err = w.unknownStep(name, step, ErrNotPending)
		return View{}, err
	}
	matchErr := matchAttempt(attempt, expected)
	if matchErr != nil {
		return View{}, matchErr
	}
	if attempt.stale {
		return View{}, ErrStaleFinish
	}

	attempt.State = state
	attempt.Decided = w.now()
	attempt.Reason = reason
	if state == StateRefined {
		attempt.Refine = kind
	}
	g.setCurrent(attempt)
	view, err := w.view(ctx, g)
	if err != nil {
		return View{}, err
	}
	err = w.settle(ctx, view)
	if err != nil {
		return View{}, err
	}
	err = w.save(g)
	if err != nil {
		return View{}, err
	}
	return view, nil
}

// Файлы меняются раньше, чем сохраняется решение, поэтому каждое решение
// повторяемо: если прошлый вызов успел поменять файлы и упал на сохранении,
// повтор видит результат и только сохраняет состояние. Accept оставляет файлы
// как есть, но только если они совпадают с post (или с post плюс запись этой
// попытки в отчёте); rollback и refine возвращают worktree к pre.
func (w Workspace) settle(ctx context.Context, v View) error {
	a := v.Attempt
	repo, err := w.worktreeRepo(ctx, v.Gate.Change)
	if err != nil {
		return err
	}
	err = w.checkHead(ctx, repo, v.Gate.Change, a)
	if err != nil {
		return err
	}
	if a.State != StateAccepted {
		return revert(ctx, repo, a)
	}

	diverged, err := repo.Diverged(ctx, a.Post)
	if err != nil {
		return fmt.Errorf(postDiffErr, err)
	}
	report := w.reportPath(v.Gate.Change)
	if len(diverged) == 0 {
		if v.Checks.Fast != checks.StatePassed && a.Reason == "" {
			return PreflightError{
				fmt.Sprintf("fast: %s; выполните sdd check fast в worktree или укажите --reason", v.Checks.Fast),
			}
		}
		if w.chain != nil {
			return appendChainReport(ctx, repo, v, report)
		}
		return appendReport(v, report)
	}
	if slices.Equal(diverged, []string{report}) && reported(ctx, repo, v, report, true) {
		return nil
	}
	return vcs.DivergedError{Files: diverged}
}

func revert(ctx context.Context, repo vcs.Repo, a Attempt) error {
	left, err := repo.Diverged(ctx, a.Pre)
	if err != nil {
		return fmt.Errorf(preDiffErr, err)
	}
	if len(left) == 0 {
		return nil
	}
	before, err := repo.LoadUntracked(ctx, a.ignored, a.dirs)
	if err != nil {
		return fmt.Errorf("вернуть worktree к pre: %w", err)
	}
	err = repo.Restore(ctx, a.Pre, a.Post, before)
	if err != nil {
		return fmt.Errorf("вернуть worktree к pre: %w", err)
	}
	return nil
}

// Попытка в running отменяется возвратом к pre; то, что шаг успел сделать,
// остаётся в post-снапшоте попытки. Повтор после сбоя берёт уже снятый post, а
// не снимает новый: иначе post запомнил бы наполовину откаченное дерево.
func (w Workspace) Abort(ctx context.Context, name, step string) (View, error) {
	unlock, err := w.beginStep(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	defer unlock()

	g, err := w.read(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	attempt, ok := g.Current()
	if !ok {
		err = w.unknownStep(name, step, ErrNotRunning)
		return View{}, err
	}
	if attempt.State != StateRunning && attempt.State != StatePending {
		return View{}, ErrNotRunning
	}
	repo, err := w.worktreeRepo(ctx, name)
	if errors.Is(err, vcs.ErrLostWorktree) || errors.Is(err, vcs.ErrUnlinkedWorktree) {
		return w.abortWithoutWorktree(ctx, g, attempt)
	}
	if err != nil {
		return View{}, err
	}
	if attempt.State != StateRunning {
		return View{}, ErrNotRunning
	}
	err = w.checkHead(ctx, repo, name, attempt)
	if err != nil {
		return View{}, err
	}
	changed, err := repo.Diverged(ctx, attempt.Pre)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	if len(changed) > 0 {
		attempt, err = w.abortWork(ctx, repo, &g, attempt)
		if err != nil {
			return View{}, err
		}
	}
	return w.closeAborted(ctx, g, attempt)
}

func (w Workspace) abortWork(ctx context.Context, repo vcs.Repo, g *Gate, a Attempt) (Attempt, error) {
	if a.Post == "" {
		ref := w.snapshotRef(g.Change, g.Step, a.Number, snapPost)
		message := snapshotMessage(g.Change, g.Step, a.Number, snapPost)
		post, err := repo.Snapshot(ctx, ref, message)
		if err != nil {
			return Attempt{}, fmt.Errorf(stepErr, g.Step, g.Change, err)
		}
		a.Post = post
		g.setCurrent(a)
		if err := w.save(*g); err != nil {
			return Attempt{}, err
		}
	}
	if err := revert(ctx, repo, a); err != nil {
		return Attempt{}, err
	}
	return a, nil
}

// Без отката закрывается только попытка, у которой нет каталога: каталог, о
// котором git забыл (репозиторий перенесли), хранит работу шага, и она ушла бы
// в pre следующей попытки мимо гейта.
func (w Workspace) abortWithoutWorktree(ctx context.Context, g Gate, a Attempt) (View, error) {
	wtPath := w.worktreePath(g.Change)
	_, err := os.Lstat(wtPath)
	if err == nil {
		return View{}, fmt.Errorf(stateLinkErr, ErrUnlinkedDir, wtPath)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return View{}, fmt.Errorf(worktreeErr, g.Change, err)
	}
	return w.closeAborted(ctx, g, a)
}

func (w Workspace) closeAborted(ctx context.Context, g Gate, a Attempt) (View, error) {
	a.State = StateAborted
	a.Decided = w.now()
	g.setCurrent(a)
	if err := w.save(g); err != nil {
		return View{}, err
	}
	return w.view(ctx, g)
}

func (w Workspace) Comment(ctx context.Context, name, step, file string, line int, text string) (View, error) {
	return w.comment(ctx, name, step, nil, file, line, text)
}

// CommentExpected добавляет комментарий только к показанной версии гейта.
func (w Workspace) CommentExpected(
	ctx context.Context,
	name, step string,
	expected ExpectedVersion,
	file string,
	line int,
	text string,
) (View, error) {
	return w.comment(ctx, name, step, &expected, file, line, text)
}

func (w Workspace) comment(
	ctx context.Context,
	name, step string,
	expected *ExpectedVersion,
	file string,
	line int,
	text string,
) (View, error) {
	unlock, err := w.beginDecision(ctx, name, step, expected)
	if err != nil {
		return View{}, err
	}
	defer unlock()

	g, err := w.read(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	attempt, ok := g.Current()
	if !ok {
		err = w.unknownStep(name, step, ErrNotPending)
		return View{}, err
	}
	matchErr := matchAttempt(attempt, expected)
	if matchErr != nil {
		return View{}, matchErr
	}
	if !validFile(file) {
		return View{}, ErrBadPath
	}
	repo, err := w.worktreeRepo(ctx, name)
	if err != nil {
		return View{}, err
	}
	unfinished, err := w.acceptStarted(ctx, repo, g)
	if err != nil {
		return View{}, err
	}
	if unfinished {
		return View{}, ErrAcceptUnfinished
	}
	err = checkPlace(ctx, repo, attempt.Post, file, line)
	if err != nil {
		return View{}, err
	}

	comments, err := w.comments(name, step)
	if err != nil {
		return View{}, err
	}
	entry := Comment{Attempt: attempt.Number, File: path.Clean(file), Line: line, Text: oneLine(text)}
	comments = append(comments, entry)
	err = w.saveComments(name, step, comments)
	if err != nil {
		return View{}, err
	}
	return w.view(ctx, g)
}

func checkPlace(ctx context.Context, repo vcs.Repo, post, file string, line int) error {
	exists, err := repo.HasFile(ctx, post, file)
	if err != nil {
		return fmt.Errorf("найти %s в post: %w", file, err)
	}
	if !exists {
		return ErrNoFile
	}
	data, err := repo.ReadBlob(ctx, post, file)
	if err != nil {
		return fmt.Errorf("прочитать %s из post: %w", file, err)
	}
	if line < 1 || line > lineCount(data) {
		return ErrLineRange
	}
	return nil
}

// Комментарий после прерванного accept изменил бы запись, которую повтор accept
// ищет в отчёте, и гейт заперся бы.
func (w Workspace) acceptStarted(ctx context.Context, repo vcs.Repo, g Gate) (bool, error) {
	a, _ := g.Current()
	diverged, err := repo.Diverged(ctx, a.Post)
	if err != nil {
		return false, fmt.Errorf(postDiffErr, err)
	}
	report := w.reportPath(g.Change)
	if !slices.Equal(diverged, []string{report}) {
		return false, nil
	}
	v, err := w.view(ctx, g)
	if err != nil {
		return false, err
	}
	v.Attempt.State = StateAccepted
	started := reported(ctx, repo, v, report, false)
	return started, nil
}

func (w Workspace) Show(ctx context.Context, name, step string) (View, error) {
	return w.showWith(ctx, name, step, w.read)
}

// ShowStored показывает записанный post, не опережая замену YAML при finish.
func (w Workspace) ShowStored(ctx context.Context, name, step string) (View, error) {
	return w.showWith(ctx, name, step, w.readStored)
}

func (w Workspace) showWith(ctx context.Context, name, step string, read gateReader) (View, error) {
	if err := w.checkName(ctx, name); err != nil {
		return View{}, err
	}
	if err := w.checkLinks(name); err != nil {
		return View{}, err
	}
	if !model.ValidStep(step) {
		steps := w.knownSteps(name)
		return View{}, NotFoundError{Step: step, Steps: steps}
	}
	g, err := read(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	if len(g.Attempts) == 0 {
		err = w.unknownStep(name, step, NoAttemptsError{Step: step})
		return View{}, err
	}
	return w.view(ctx, g)
}

func (w Workspace) List(ctx context.Context, names []string) ([]View, error) {
	return w.listWith(ctx, names, w.read)
}

func (w Workspace) ListStored(ctx context.Context, names []string) ([]View, error) {
	return w.listWith(ctx, names, w.readStored)
}

func (w Workspace) listWith(ctx context.Context, names []string, read gateReader) ([]View, error) {
	if len(names) == 0 {
		if err := w.checkDirs(gatesDir, worktreeDir); err != nil {
			return nil, err
		}
		all, err := w.entries(gatesDir)
		if err != nil {
			return nil, err
		}
		names = all
	}
	var views []View
	for _, name := range names {
		if w.repo.CheckRefName(ctx, name) != nil {
			continue
		}
		gates, err := w.gatesWith(ctx, name, read)
		if err != nil {
			return nil, err
		}
		for _, g := range gates {
			view, err := w.view(ctx, g)
			if err != nil {
				return nil, err
			}
			views = append(views, view)
		}
	}
	return views, nil
}

func (w Workspace) view(ctx context.Context, g Gate) (View, error) {
	attempt, _ := g.Current()
	wtPath := w.worktreePath(g.Change)
	v := View{Gate: g, Attempt: attempt, Worktree: wtPath}
	if attempt.Post != "" {
		outcomes, err := w.checkOutcomes(ctx, attempt.Post)
		if err != nil {
			return View{}, err
		}
		v.Checks = outcomes
		files, err := w.repo.Changes(ctx, attempt.Pre, attempt.Post)
		if err != nil {
			return View{}, fmt.Errorf(stepErr, g.Step, g.Change, err)
		}
		v.Files = files
	}
	comments, err := w.comments(g.Change, g.Step)
	if err != nil {
		return View{}, err
	}
	v.Comments = ofAttempt(comments, attempt.Number)
	return v, nil
}

func (w Workspace) checkOutcomes(ctx context.Context, post string) (CheckOutcomes, error) {
	tree, err := w.repo.CommitTree(ctx, post)
	if err != nil {
		return CheckOutcomes{}, fmt.Errorf("проверки post: %w", err)
	}
	fast, err := w.Outcome(tree, checks.LevelFast)
	if err != nil {
		return CheckOutcomes{}, err
	}
	full, err := w.Outcome(tree, checks.LevelFull)
	if err != nil {
		return CheckOutcomes{}, err
	}
	return CheckOutcomes{Fast: fast, Full: full}, nil
}

func lineCount(data []byte) int {
	n := bytes.Count(data, []byte(lineBreak))
	if len(data) > 0 && !bytes.HasSuffix(data, []byte(lineBreak)) {
		n++
	}
	return n
}

// Одна строка без управляющих символов: перевод строки в тексте сделал бы из
// записи в report.md новую строку markdown, вплоть до чекбокса.
func oneLine(text string) string {
	clean := strings.Map(func(r rune) rune {
		if invisible(r) {
			return space
		}
		return r
	}, text)
	return strings.TrimSpace(clean)
}
