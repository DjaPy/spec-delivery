package lint

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/djapy/workflow-sdd/internal/change"
	"github.com/djapy/workflow-sdd/internal/mdscan"
	"github.com/djapy/workflow-sdd/internal/model"
	"github.com/djapy/workflow-sdd/internal/project"
	"github.com/djapy/workflow-sdd/internal/tasksmd"
)

const (
	RuleUnreadable          = "unreadable"
	RuleTasksMissing        = "tasks-missing"
	RuleProposalMissing     = "proposal-missing"
	RuleUnclosedFence       = "unclosed-fence"
	RuleUnclosedComment     = "unclosed-comment"
	RuleNoTasks             = "no-tasks"
	RuleUnknownSection      = "unknown-section"
	RuleDuplicateSection    = "duplicate-section"
	RuleTasksOutsideSection = "tasks-outside-section"
	RuleImplNumbering       = "impl-numbering"
	RuleReviewMissing       = "review-missing"
	RuleFixesMissingRerun   = "fixes-missing-rerun"
	RuleModeMissing         = "mode-missing"
	RuleModeUnrecognized    = "mode-unrecognized"

	RuleHiddenCheckbox      = "hidden-checkbox"
	RuleNonstandardCheckbox = "nonstandard-checkbox"
	RuleEmptySection        = "empty-section"
	RuleSectionOrder        = "section-order"
)

const rerunItem = "re-run review on fixes"

var rules = []rule{
	{RuleUnreadable, LevelError, unreadable},
	{RuleTasksMissing, LevelError, tasksMissing},
	{RuleProposalMissing, LevelError, proposalMissing},
	{RuleUnclosedFence, LevelError, unclosedFence},
	{RuleUnclosedComment, LevelError, unclosedComment},
	{RuleNoTasks, LevelError, noTasks},
	{RuleUnknownSection, LevelError, unknownSection},
	{RuleDuplicateSection, LevelError, duplicateSection},
	{RuleTasksOutsideSection, LevelError, tasksOutsideSection},
	{RuleImplNumbering, LevelError, implNumbering},
	{RuleReviewMissing, LevelError, reviewMissing},
	{RuleFixesMissingRerun, LevelError, fixesMissingRerun},
	{RuleModeMissing, LevelError, modeMissing},
	{RuleModeUnrecognized, LevelError, modeUnrecognized},

	{RuleHiddenCheckbox, LevelWarning, hiddenCheckbox},
	{RuleNonstandardCheckbox, LevelWarning, nonstandardCheckbox},
	{RuleEmptySection, LevelWarning, emptySection},
	{RuleSectionOrder, LevelWarning, sectionOrder},
}

// Нечитаемый артефакт — находка, а не обрыв: остальные change'и проверяются,
// а код выхода 13 команда выставляет по самой находке.
func unreadable(a artifacts) []hit {
	var hits []hit
	for _, f := range []struct {
		path string
		err  error
	}{
		{a.tasks.path, a.tasks.readErr},
		{a.proposal.path, a.proposal.readErr},
	} {
		if f.err == nil {
			continue
		}
		hits = append(hits, hit{File: f.path, Message: "артефакт не читается: " + reason(f.err)})
	}
	return hits
}

// Путь уже стоит в находке, поэтому из ошибки чтения берётся только причина.
func reason(err error) string {
	var readErr project.ReadError
	if errors.As(err, &readErr) {
		return readErr.Reason
	}
	return err.Error()
}

func tasksMissing(a artifacts) []hit {
	if a.tasks.exists || a.tasks.readErr != nil {
		return nil
	}
	return []hit{{File: a.tasks.path, Message: "нет файла " + change.TasksFile}}
}

func proposalMissing(a artifacts) []hit {
	if a.proposal.exists || a.proposal.readErr != nil {
		return nil
	}
	return []hit{{File: a.proposal.path, Message: "нет файла " + change.ProposalFile}}
}

func unclosedFence(a artifacts) []hit {
	const message = "блок кода открыт здесь и не закрыт до конца файла"

	var hits []hit
	if a.tasks.unclosed.Fence > 0 {
		hits = append(hits, hit{File: a.tasks.path, Line: a.tasks.unclosed.Fence, Message: message})
	}
	if a.proposal.unclosed.Fence > 0 {
		hits = append(hits, hit{File: a.proposal.path, Line: a.proposal.unclosed.Fence, Message: message})
	}
	return hits
}

func unclosedComment(a artifacts) []hit {
	const message = "HTML-комментарий открыт здесь и не закрыт до конца файла"

	var hits []hit
	if a.tasks.unclosed.Comment > 0 {
		hits = append(hits, hit{File: a.tasks.path, Line: a.tasks.unclosed.Comment, Message: message})
	}
	if a.proposal.unclosed.Comment > 0 {
		hits = append(hits, hit{File: a.proposal.path, Line: a.proposal.unclosed.Comment, Message: message})
	}
	return hits
}

func noTasks(a artifacts) []hit {
	if !a.tasks.parsed() || a.tasks.total > 0 {
		return nil
	}
	return []hit{{File: a.tasks.path, Message: "нет ни одной задачи"}}
}

func unknownSection(a artifacts) []hit {
	var hits []hit
	for _, s := range named(a.tasks) {
		if s.Kind == model.KindUnclassified {
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    s.Line,
				Message: fmt.Sprintf("заголовок %q не из словаря разделов", s.Heading),
			})
		}
	}
	return hits
}

func duplicateSection(a artifacts) []hit {
	var hits []hit
	seen := map[string]int{}
	for _, s := range named(a.tasks) {
		key := strings.ToLower(s.Heading)
		if first, ok := seen[key]; ok {
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    s.Line,
				Message: fmt.Sprintf("заголовок %q уже был на строке %d", s.Heading, first),
			})
			continue
		}
		seen[key] = s.Line
	}
	return hits
}

func tasksOutsideSection(a artifacts) []hit {
	if !a.tasks.parsed() {
		return nil
	}

	first := math.MaxInt
	if sections := named(a.tasks); len(sections) > 0 {
		first = sections[0].Line
	}

	var hits []hit
	for _, l := range a.tasks.boxes {
		if l.Num > first {
			break
		}
		if counted(l) {
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    l.Num,
				Message: "задача стоит до первого заголовка ##, её некому исполнять",
			})
		}
	}
	return hits
}

func implNumbering(a artifacts) []hit {
	expected := 1
	for _, s := range named(a.tasks) {
		if s.Kind != model.KindImpl {
			continue
		}
		if s.Number != expected {
			return []hit{{
				File:    a.tasks.path,
				Line:    s.Line,
				Message: fmt.Sprintf("ожидался номер %d, стоит %d", expected, s.Number),
			}}
		}
		expected++
	}
	return nil
}

func reviewMissing(a artifacts) []hit {
	if !a.tasks.parsed() {
		return nil
	}
	if _, ok := sectionOf(a.tasks, model.KindReview); ok {
		return nil
	}
	return []hit{{File: a.tasks.path, Message: "нет раздела ## Review"}}
}

func fixesMissingRerun(a artifacts) []hit {
	section, ok := sectionOf(a.tasks, model.KindFixes)
	if !ok {
		return nil
	}

	last, found := lastTask(a.tasks, section)
	if !found {
		return []hit{{
			File:    a.tasks.path,
			Line:    section.Line,
			Message: "в разделе нет пункта «Re-run review on fixes»",
		}}
	}
	if !strings.HasSuffix(strings.ToLower(last.text), rerunItem) {
		return []hit{{
			File:    a.tasks.path,
			Line:    last.line,
			Message: "последний пункт раздела — не «Re-run review on fixes»",
		}}
	}
	return nil
}

func modeMissing(a artifacts) []hit {
	if !a.proposal.exists || a.proposal.mode.Mode.Reason != model.ReasonModeMissing {
		return nil
	}
	return []hit{{File: a.proposal.path, Message: "нет раздела ## Mode"}}
}

func modeUnrecognized(a artifacts) []hit {
	if !a.proposal.exists || a.proposal.mode.Mode.Reason != model.ReasonModeUnrecognized {
		return nil
	}
	return []hit{{
		File:    a.proposal.path,
		Line:    a.proposal.mode.Line,
		Message: fmt.Sprintf("режим задаётся токеном %s или %s", model.ModeAutonomous, model.ModeInteractive),
	}}
}

// Правило срабатывает только там, где ядро строку действительно не посчитало:
// чекбокс в начале строки внутри HTML-блока ядро считает, и находка о том, что
// он «не считается задачей», была бы неправдой.
func hiddenCheckbox(a artifacts) []hit {
	if !a.tasks.parsed() {
		return nil
	}

	var hits []hit
	for _, l := range a.tasks.boxes {
		if (!l.Table && !l.HTML) || counted(l) {
			continue
		}
		hits = append(hits, hit{
			File:    a.tasks.path,
			Line:    l.Num,
			Message: "задача внутри таблицы или HTML-блока не считается задачей",
		})
	}
	return hits
}

func nonstandardCheckbox(a artifacts) []hit {
	if !a.tasks.parsed() {
		return nil
	}

	var hits []hit
	for _, l := range a.tasks.boxes {
		box, ok := tasksmd.ParseCheckbox(l.Text)
		switch {
		case !ok:
			if l.Table || l.HTML {
				continue
			}
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    l.Num,
				Message: "строка похожа на задачу, но задачей не считается",
			})
		case box.Marker != "-":
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    l.Num,
				Message: fmt.Sprintf("маркер списка %q вместо %q", box.Marker, "-"),
			})
		case !slices.Contains([]string{"", "x", "X"}, strings.TrimSpace(box.Box)):
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    l.Num,
				Message: fmt.Sprintf("отметка %q читается как невыполненная задача", box.Box),
			})
		}
	}
	return hits
}

// Содержимое блоков кода и HTML-комментариев не задача и не находка: ядро его
// не считает, и правила о нём молчат.
func skipped(l mdscan.Line) bool { return l.Fenced || l.Comment }

func counted(l mdscan.Line) bool {
	_, ok := tasksmd.ParseCheckbox(l.Text)
	return ok
}

func emptySection(a artifacts) []hit {
	if a.tasks.total == 0 {
		return nil
	}

	var hits []hit
	for _, s := range named(a.tasks) {
		if s.Kind != model.KindUnclassified && s.Total == 0 {
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    s.Line,
				Message: fmt.Sprintf("раздел %q без задач", s.Heading),
			})
		}
	}
	return hits
}

// Разделы агента исполняются в порядке файла, поэтому ревью после правок или
// работа после ревью означают шаги, которые пойдут не в том порядке.
func sectionOrder(a artifacts) []hit {
	order := map[model.Kind]int{model.KindImpl: 0, model.KindReview: 1, model.KindFixes: 2}

	var (
		hits []hit
		prev model.Section
	)
	for _, s := range named(a.tasks) {
		rank, ok := order[s.Kind]
		if !ok {
			continue
		}
		if prev.Heading != "" && rank < order[prev.Kind] {
			hits = append(hits, hit{
				File:    a.tasks.path,
				Line:    s.Line,
				Message: fmt.Sprintf("раздел %q идёт после %q", s.Heading, prev.Heading),
			})
		}
		prev = s
	}
	return hits
}

func named(f tasksFile) []model.Section {
	if !f.parsed() {
		return nil
	}
	sections := make([]model.Section, 0, len(f.sections))
	for _, s := range f.sections {
		if s.Heading != model.PreambleHeading {
			sections = append(sections, s)
		}
	}
	return sections
}

func sectionOf(f tasksFile, kind model.Kind) (model.Section, bool) {
	for _, s := range named(f) {
		if s.Kind == kind {
			return s, true
		}
	}
	return model.Section{}, false
}

type task struct {
	line int
	text string
}

func lastTask(f tasksFile, section model.Section) (task, bool) {
	end := math.MaxInt
	for _, s := range f.sections {
		if s.Line > section.Line {
			end = s.Line
			break
		}
	}

	var (
		last  task
		found bool
	)
	for _, l := range f.boxes {
		if l.Num <= section.Line || l.Num >= end {
			continue
		}
		if box, ok := tasksmd.ParseCheckbox(l.Text); ok {
			last, found = task{line: l.Num, text: box.Text}, true
		}
	}
	return last, found
}
