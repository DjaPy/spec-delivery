package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/tasksmd"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const currentDir = "."

func Steps(sections []model.Section) []string {
	var steps []string
	for _, s := range sections {
		id := model.StepID(s.Kind, s.Number)
		if id != "" && !slices.Contains(steps, id) {
			steps = append(steps, id)
		}
	}
	return steps
}

func stepSection(sections []model.Section, step string) (model.Section, bool) {
	for _, s := range sections {
		id := model.StepID(s.Kind, s.Number)
		if id == step {
			return s, true
		}
	}
	return model.Section{}, false
}

func validFile(file string) bool {
	if !fs.ValidPath(file) || file == currentDir {
		return false
	}
	hidden := strings.ContainsFunc(file, invisible)
	return !hidden
}

func invisible(r rune) bool {
	control := unicode.IsControl(r)
	format := unicode.Is(unicode.Cf, r)
	return control || format
}

func (w Workspace) Start(ctx context.Context, name, step string) (View, error) {
	unlock, err := w.begin(ctx, name)
	if err != nil {
		return View{}, err
	}
	defer unlock()

	view, err := w.start(ctx, name, step)
	return view, err
}

func (w Workspace) start(ctx context.Context, name, step string) (View, error) {
	section, err := w.startable(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	err = w.checkIdle(ctx, name)
	if err != nil {
		return View{}, err
	}
	tasks := w.tasksPath(name)
	wt, err := w.checkedWorktree(ctx, name, tasks)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	checkout, err := w.executionProject(ctx, name)
	if err != nil {
		return View{}, err
	}
	repo := checkout.Repo
	g, err := w.read(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	attempt := Attempt{Number: len(g.Attempts) + 1, State: StateRunning, Started: w.now()}
	input, refined := refineInput(g)
	if refined {
		attempt.Refine = input.Refine
	}

	ref := w.snapshotRef(name, step, attempt.Number, snapPre)
	message := snapshotMessage(name, step, attempt.Number, snapPre)
	attempt.Pre, err = repo.Snapshot(ctx, ref, message)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	untracked, err := repo.Untracked(ctx, attempt.Pre)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	ignoredRef := w.snapshotRef(name, step, attempt.Number, snapIgnored)
	dirsRef := w.snapshotRef(name, step, attempt.Number, snapDirs)
	err = repo.SaveUntracked(ctx, ignoredRef, dirsRef, untracked)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	comments, err := w.comments(name, step)
	if err != nil {
		return View{}, err
	}
	comments = slices.DeleteFunc(comments, func(c Comment) bool { return c.Attempt == attempt.Number })
	if refined {
		comments = append(comments, carry(comments, input.Number, attempt.Number)...)
		err = w.saveComments(name, step, comments)
		if err != nil {
			return View{}, err
		}
	}
	g.Heading = section.Heading
	g.Attempts = append(g.Attempts, attempt)
	err = w.save(g)
	if err != nil {
		return View{}, err
	}
	current := ofAttempt(comments, attempt.Number)
	view := View{Gate: g, Attempt: attempt, Worktree: wt.Path, Comments: current}
	return view, nil
}

// refineInput uses the last non-aborted attempt: aborting an attempt does not
// discard the feedback on the previous one.
func refineInput(g Gate) (Attempt, bool) {
	for i := len(g.Attempts) - 1; i >= 0; i-- {
		a := g.Attempts[i]
		if a.State == StateAborted {
			continue
		}
		refined := a.State == StateRefined
		return a, refined
	}
	return Attempt{}, false
}

// startable checks the section before the branch and worktree are created.
// A step can start only if its section can be identified and has open tasks.
func (w Workspace) startable(ctx context.Context, name, step string) (model.Section, error) {
	data, err := w.startTasks(ctx, name)
	if err != nil {
		return model.Section{}, err
	}
	section, err := sectionToStart(data, step)
	return section, err
}

func sectionToStart(data []byte, step string) (model.Section, error) {
	sections, unclosed := tasksmd.Parse(data)
	if unclosed != (mdscan.Unclosed{}) {
		return model.Section{}, ErrBrokenTasks
	}
	section, ok := stepSection(sections, step)
	if !ok {
		steps := Steps(sections)
		return model.Section{}, NotFoundError{Step: step, Steps: steps}
	}
	if section.Open == 0 {
		return model.Section{}, ErrSectionClosed
	}
	return section, nil
}

func (w Workspace) startTasks(ctx context.Context, name string) ([]byte, error) {
	tasks := w.tasksPath(name)
	wtPath := w.worktreePath(name)
	if _, err := os.Lstat(wtPath); err == nil {
		checkout, verifyErr := w.executionProject(ctx, name)
		if verifyErr != nil {
			return nil, verifyErr
		}
		return readWorktreeFile(checkout.Repo.Dir(), tasks)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf(worktreeErr, wtPath, err)
	}
	base, err := w.repo.ChangeBase(ctx, name)
	if err != nil {
		return nil, fmt.Errorf(changeErr, name, err)
	}
	committed, err := w.repo.HasFile(ctx, base, tasks)
	if err != nil {
		return nil, fmt.Errorf(changeErr, name, err)
	}
	if !committed {
		return nil, fmt.Errorf(changeErr, name, vcs.ErrNotCommitted)
	}
	data, err := w.repo.ReadBlob(ctx, base, tasks)
	if err != nil {
		return nil, fmt.Errorf(changeErr, name, err)
	}
	return data, nil
}

func (w Workspace) Finish(ctx context.Context, name, step string) (View, error) {
	unlock, err := w.beginStep(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	defer unlock()

	view, err := w.finish(ctx, name, step)
	return view, err
}

func (w Workspace) finish(ctx context.Context, name, step string) (View, error) {
	g, err := w.read(ctx, name, step)
	if err != nil {
		return View{}, err
	}
	attempt, ok := g.Current()
	if !ok {
		err = w.unknownStep(name, step, ErrNotStarted)
		return View{}, err
	}
	if attempt.State != StateRunning && attempt.State != StatePending {
		return View{}, ErrNotStarted
	}
	wtPath := w.worktreePath(name)
	repo, err := w.worktreeRepo(ctx, name)
	if err != nil {
		return View{}, err
	}
	err = w.checkHead(ctx, repo, name, attempt)
	if err != nil {
		return View{}, err
	}
	tasks := w.tasksPath(name)

	preTasks, err := checkWork(ctx, repo, wtPath, tasks, attempt.Pre)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}

	ref := w.snapshotRef(name, step, attempt.Number, snapPost)
	message := snapshotMessage(name, step, attempt.Number, snapPost)
	attempt.Post, err = repo.Snapshot(ctx, ref, message)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	postTasks, err := repo.ReadBlob(ctx, attempt.Post, tasks)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	hidden, err := hiddenFindings(ctx, repo, attempt)
	if err != nil {
		return View{}, fmt.Errorf(stepErr, step, name, err)
	}
	attempt.State = StatePending
	attempt.Findings = findings(step, tasks, preTasks, postTasks)
	attempt.Findings = append(attempt.Findings, hidden...)
	g.setCurrent(attempt)
	err = w.save(g)
	if err != nil {
		return View{}, err
	}
	return w.view(ctx, g)
}

func checkWork(ctx context.Context, repo vcs.Repo, wtPath, tasks, pre string) ([]byte, error) {
	changed, err := repo.Diverged(ctx, pre)
	if err != nil {
		return nil, fmt.Errorf(preDiffErr, err)
	}
	if len(changed) == 0 {
		return nil, ErrEmptyDiff
	}
	info, err := worktreeInfo(wtPath, tasks)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrTasksMissing
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrTasksLink
	}
	inPre, err := repo.HasFile(ctx, pre, tasks)
	if err != nil {
		return nil, fmt.Errorf("прочитать tasks.md из pre: %w", err)
	}
	if !inPre {
		return nil, ErrTasksNotInPre
	}
	preTasks, err := repo.ReadBlob(ctx, pre, tasks)
	if err != nil {
		return nil, fmt.Errorf("прочитать tasks.md из pre: %w", err)
	}
	marksOnly, err := onlyMarks(changed, tasks, preTasks, wtPath)
	if err != nil {
		return nil, err
	}
	if marksOnly {
		return nil, ErrOnlyMarks
	}
	return preTasks, nil
}

func onlyMarks(changed []string, tasks string, pre []byte, wtPath string) (bool, error) {
	if !slices.Equal(changed, []string{tasks}) {
		return false, nil
	}
	current, err := readWorktreeFile(wtPath, tasks)
	if err != nil {
		return false, err
	}
	before := tasksmd.ClearMarks(pre)
	after := tasksmd.ClearMarks(current)
	same := bytes.Equal(before, after)
	return same, nil
}

// findings flags tasks left open in the step's section and tasks checked off
// in other sections. These findings do not block the gate; the user decides.
func findings(step, file string, pre, post []byte) []Finding {
	var (
		found   []Finding
		current string
	)
	mdscan.Walk(post, func(line mdscan.Line) {
		if line.Fenced || line.Comment {
			return
		}
		if line.Heading != "" {
			kind, number := model.ClassifyHeading(line.Heading)
			current = model.StepID(kind, number)
			return
		}
		box, ok := tasksmd.ParseCheckbox(line.Text)
		if !ok || box.Done() || current != step {
			return
		}
		message := "задача раздела шага не отмечена: " + box.Text
		found = append(found, Finding{Rule: RuleSectionOpen, File: file, Line: line.Num, Message: message})
	})

	preSections, _ := tasksmd.Parse(pre)
	postSections, _ := tasksmd.Parse(post)
	doneBefore := make(map[string]int, len(preSections))
	for _, s := range preSections {
		doneBefore[s.Heading] += s.Done
	}
	for _, s := range postSections {
		id := model.StepID(s.Kind, s.Number)
		before := doneBefore[s.Heading]
		if id == step || s.Done <= before {
			continue
		}
		message := fmt.Sprintf("в разделе «%s» отмечено больше задач, чем до шага: %d → %d", s.Heading, before, s.Done)
		found = append(found, Finding{Rule: RuleOutsideSection, File: file, Line: s.Line, Message: message})
	}
	return found
}

func (w Workspace) checkIdle(ctx context.Context, name string) error {
	gates, err := w.gatesOf(ctx, name)
	if err != nil {
		return err
	}
	for _, g := range gates {
		current, _ := g.Current()
		switch current.State {
		case StateRunning:
			return fmt.Errorf("%w: шаг %s", ErrStepRunning, g.Step)
		case StatePending:
			return PendingError{Change: name, Step: g.Step}
		}
	}
	return nil
}

func (w Workspace) knownSteps(name string) []string {
	tasks := w.tasksPath(name)
	data, err := readWorktreeFile(w.worktreePath(name), tasks)
	if err != nil {
		data, err = readWorktreeFile(w.Root(), tasks)
	}
	if err != nil {
		return nil
	}
	sections, _ := tasksmd.Parse(data)
	return Steps(sections)
}

func (w Workspace) unknownStep(name, step string, known error) error {
	steps := w.knownSteps(name)
	if slices.Contains(steps, step) {
		return known
	}
	return NotFoundError{Step: step, Steps: steps}
}

func (w Workspace) checkName(ctx context.Context, name string) error {
	if err := w.repo.CheckRefName(ctx, name); err != nil {
		return fmt.Errorf(changeErr, name, err)
	}
	return nil
}

func (w Workspace) begin(ctx context.Context, name string) (func(), error) {
	return w.beginWithLock(ctx, name, w.lockStep)
}

// Validate the change name and set up .sdd/ with its own .gitignore before
// locking: the name is used in both a path under .sdd/ and a Git ref.
func (w Workspace) beginWithLock(
	ctx context.Context, name string, lock func(context.Context, string) (func(), error),
) (func(), error) {
	if w.verifyBinding != nil {
		if err := w.verifyBinding(ctx); err != nil {
			return nil, err
		}
	}
	if err := w.checkName(ctx, name); err != nil {
		return nil, err
	}
	if err := w.ensureState(); err != nil {
		return nil, err
	}
	if err := w.checkLinks(name); err != nil {
		return nil, err
	}
	return lock(ctx, name)
}

func (w Workspace) beginStep(ctx context.Context, name, step string) (func(), error) {
	return w.beginStepWithLock(ctx, name, step, w.lockStep)
}

func (w Workspace) beginStepWithLock(
	ctx context.Context,
	name, step string,
	lock func(context.Context, string) (func(), error),
) (func(), error) {
	unlock, err := w.beginWithLock(ctx, name, lock)
	if err != nil {
		return nil, err
	}
	if !model.ValidStep(step) {
		unlock()
		steps := w.knownSteps(name)
		return nil, NotFoundError{Step: step, Steps: steps}
	}
	return unlock, nil
}

func hiddenFindings(ctx context.Context, repo vcs.Repo, a Attempt) ([]Finding, error) {
	before, err := repo.LoadUntracked(ctx, a.ignored, a.dirs)
	if err != nil {
		return nil, fmt.Errorf(rulesErr, err)
	}
	hidden, err := repo.HiddenRules(ctx, a.Post, before.Ignored)
	if err != nil {
		return nil, fmt.Errorf(rulesErr, err)
	}
	found := make([]Finding, 0, len(hidden))
	for _, file := range hidden {
		message := "шаг создал правило игнорирования, которое прячет и себя: созданное под ним гейт не видит, " +
			"откат откажет"
		found = append(found, Finding{Rule: RuleHiddenIgnore, File: file, Message: message})
	}
	return found, nil
}

func worktreeInfo(dir, file string) (fs.FileInfo, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf(worktreeErr, dir, err)
	}
	defer root.Close()
	info, err := root.Lstat(filepath.FromSlash(file))
	if err != nil {
		return nil, fmt.Errorf(worktreeErr, dir, err)
	}
	return info, nil
}

func readWorktreeFile(dir, file string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf(worktreeErr, dir, err)
	}
	defer root.Close()
	data, err := project.ReadFile(root.FS(), file)
	if err != nil {
		return nil, fmt.Errorf(worktreeErr, dir, err)
	}
	return data, nil
}

func carry(comments []Comment, from, to int) []Comment {
	source := ofAttempt(comments, from)
	carried := make([]Comment, 0, len(source))
	for _, c := range source {
		c.Attempt = to
		if c.From == 0 {
			c.From = from
		}
		carried = append(carried, c)
	}
	return carried
}

func ofAttempt(comments []Comment, attempt int) []Comment {
	var list []Comment
	for _, c := range comments {
		if c.Attempt == attempt {
			list = append(list, c)
		}
	}
	return list
}
