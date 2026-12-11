package lint

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/tasksmd"
)

type Level string

const (
	LevelError   Level = "error"
	LevelWarning Level = "warning"
)

type Finding struct {
	Change  string
	File    string
	Line    int
	Level   Level
	Rule    string
	Message string
}

// Строгий режим поднимает уровень только на выводе: правило своего уровня не
// знает, поэтому находки одного прогона с флагом и без различаются лишь уровнем.
func Strict(findings []Finding) []Finding {
	out := slices.Clone(findings)
	for i := range out {
		if out[i].Level == LevelWarning {
			out[i].Level = LevelError
		}
	}
	return out
}

func HasUnreadable(findings []Finding) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool { return f.Rule == RuleUnreadable })
}

func CountErrors(findings []Finding) int {
	n := 0
	for _, f := range findings {
		if f.Level == LevelError {
			n++
		}
	}
	return n
}

type hit struct {
	File    string
	Line    int
	Message string
}

type rule struct {
	id    string
	level Level
	check func(artifacts) []hit
}

type artifacts struct {
	name     string
	tasks    tasksFile
	proposal proposalFile
}

type tasksFile struct {
	path     string
	exists   bool
	readErr  error
	unclosed mdscan.Unclosed
	boxes    []mdscan.Line
	sections []model.Section
	total    int
}

func (f tasksFile) parsed() bool {
	return f.exists && f.readErr == nil && f.unclosed == mdscan.Unclosed{}
}

type proposalFile struct {
	path     string
	exists   bool
	readErr  error
	unclosed mdscan.Unclosed
	mode     change.ModeAt
}

func Check(fsys fs.FS, name string) []Finding {
	findings := CheckFiles(name, fileReader(fsys))
	return findings
}

func fileReader(fsys fs.FS) func(string) ([]byte, error) {
	return func(file string) ([]byte, error) {
		data, err := project.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("прочитать артефакт: %w", err)
		}
		return data, nil
	}
}

// CheckFiles применяет те же правила к документам из коммита до создания рабочей копии.
func CheckFiles(name string, reader func(string) ([]byte, error)) []Finding {
	a := artifacts{name: name, tasks: loadTasks(reader, name), proposal: loadProposal(reader, name)}

	var findings []Finding
	for _, r := range rules {
		for _, h := range r.check(a) {
			findings = append(findings, Finding{
				Change:  name,
				File:    h.File,
				Line:    h.Line,
				Level:   r.level,
				Rule:    r.id,
				Message: h.Message,
			})
		}
	}

	slices.SortFunc(findings, func(x, y Finding) int {
		return cmp.Or(
			strings.Compare(x.File, y.File),
			x.Line-y.Line,
			strings.Compare(x.Rule, y.Rule),
		)
	})
	return findings
}

type source struct {
	path   string
	exists bool
	data   []byte
	err    error
}

// Отсутствие файла отличается от пустого файла флагом, а не пустотой data:
// пустой tasks.md — это change без задач, а не change без файла.
func read(reader func(string) ([]byte, error), name, file string) source {
	src := source{path: project.ArtifactPath(name, file)}

	data, err := reader(src.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		src.err = err
	default:
		src.exists, src.data = true, data
	}
	return src
}

func loadTasks(reader func(string) ([]byte, error), name string) tasksFile {
	src := read(reader, name, change.TasksFile)
	f := tasksFile{path: src.path, exists: src.exists, readErr: src.err}
	if !src.exists {
		return f
	}

	f.sections, f.unclosed = tasksmd.Parse(src.data)
	if !f.parsed() {
		return f
	}
	for _, s := range f.sections {
		f.total += s.Total
	}
	mdscan.Walk(src.data, func(l mdscan.Line) {
		if taskLike(l) {
			f.boxes = append(f.boxes, l)
		}
	})
	return f
}

// Правилам по строкам нужны только строки, похожие на задачу: хранить ради них
// каждую строку файла — значит держать в памяти и все пустые.
func taskLike(l mdscan.Line) bool {
	return !skipped(l) && (counted(l) || tasksmd.LooksLikeCheckbox(l.Text))
}

func loadProposal(reader func(string) ([]byte, error), name string) proposalFile {
	src := read(reader, name, change.ProposalFile)
	f := proposalFile{path: src.path, exists: src.exists, readErr: src.err}
	if !src.exists {
		return f
	}

	f.mode, f.unclosed = change.ParseMode(src.data)
	return f
}
