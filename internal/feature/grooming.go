package feature

import (
	"path"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/lint"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/tasksmd"
)

func inspectDocuments(row *Row, source documentSource) ([]Issue, bool) {
	var tasks []byte
	findings := lint.CheckFiles(row.Change, func(file string) ([]byte, error) {
		name := path.Base(file)
		data, err := source.read(name)
		if name == change.TasksFile {
			tasks = data
		}
		return data, err
	})
	findings = lint.Strict(findings)
	issues := make([]Issue, 0, len(findings))
	for _, finding := range findings {
		file := source.file(path.Base(finding.File))
		issues = append(issues, Issue{file, finding.Line, finding.Rule, finding.Message})
	}

	switch {
	case lint.HasUnreadable(findings):
		row.Groomed = readinessUnknown("документы изменения не читаются")
		return issues, true
	case lint.CountErrors(findings) > 0:
		row.Groomed = readinessNo("документы не прошли строгую проверку SDD")
	default:
		row.Groomed = CheckQuestions(tasks)
	}
	return issues, false
}

func CheckQuestions(data []byte) Grooming {
	sections, _ := tasksmd.Parse(data)
	if questions := model.CountsFor(sections, model.KindQuestions); questions.Open != 0 {
		return readinessNo("в постановке остались открытые вопросы")
	}
	return Grooming{Value: model.ReadyYes}
}
