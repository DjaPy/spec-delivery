package assignment

import (
	"bytes"
	_ "embed"
	"fmt"
	"text/template"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/review"
	"github.com/djapy/spec-delivery/internal/tasksmd"
)

//go:embed step.tmpl
var source string

var stepTemplate = template.Must(template.New("step").Parse(source))

type Request struct {
	Change   string
	Step     string
	Tasks    []byte
	Refine   gate.Refine
	Comments []gate.Comment
	Checks   checks.Run
	Repair   bool
	Review   *review.Record
	Handoff  string
	Reports  []string
}

func Text(req Request) (string, error) {
	section, err := selected(req.Tasks, req.Step)
	if err != nil {
		return "", err
	}
	data := struct {
		Request
		Directory string
		Section   string
	}{
		Request:   req,
		Directory: project.ArtifactPath(req.Change, ""),
		Section:   section,
	}
	var out bytes.Buffer
	if err := stepTemplate.Execute(&out, data); err != nil {
		return "", fmt.Errorf("составить задание раздела %s: %w", req.Step, err)
	}
	return out.String(), nil
}

// selected uses line numbers from the task parser to extract the requested section.
func selected(tasks []byte, step string) (string, error) {
	sections, broken := tasksmd.Parse(tasks)
	if broken.Fence != 0 || broken.Comment != 0 || !model.ValidStep(step) {
		return "", fmt.Errorf("неверный документ задач или идентификатор раздела %q", step)
	}
	lines := bytes.SplitAfter(tasks, []byte("\n"))
	start, end := 0, 0
	for i, s := range sections {
		if model.StepID(s.Kind, s.Number) != step {
			continue
		}
		if start != 0 {
			return "", fmt.Errorf("раздел %q повторяется в %s", step, change.TasksFile)
		}
		start, end = s.Line, len(lines)
		if i+1 < len(sections) {
			end = sections[i+1].Line - 1
		}
	}
	if start == 0 {
		return "", fmt.Errorf("раздел %q отсутствует в %s", step, change.TasksFile)
	}
	body := bytes.Join(lines[start-1:end], nil)
	return string(body), nil
}
