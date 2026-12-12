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

// Strict promotes warnings to errors only in the output. Rules are unaware of
// their severity, so findings differ only in severity with strict mode on or off.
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

// CheckFiles applies the same rules to documents from a commit before a
// worktree is created.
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

// read uses the exists flag to distinguish a missing file from an empty one.
// An empty tasks.md means the change has no tasks, not that the file is missing.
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

// taskLike identifies which lines to retain for line-based rules, so we don't
// have to keep the entire file, including blank lines, in memory.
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
