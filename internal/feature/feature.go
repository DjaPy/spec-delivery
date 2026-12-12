package feature

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
)

const (
	featuresDir  = "features"
	contextFile  = "context.md"
	registryFile = "tasks.md"
)

var (
	contextTitle = regexp.MustCompile(`^#{1,6}(?:[ \t]|$)`)
	contextLine  = regexp.MustCompile(`^ {0,3}(?:=+|-+)[ \t]*$`)
	contextRef   = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:[ \t]*\S`)
	contextList  = regexp.MustCompile(`^ {0,3}(?:[-*+>]|\d+[.)])[ \t]+`)
)

type reportState string

const (
	reportMissing    reportState = "missing"
	reportPresent    reportState = "present"
	reportInvalid    reportState = "invalid"
	reportUnreadable reportState = "unreadable"
)

type Grooming struct {
	Value  model.Readiness `json:"groomed"`
	Reason string          `json:"groomedReason,omitempty"`
}

func readinessNo(reason string) Grooming {
	return Grooming{Value: model.ReadyNo, Reason: reason}
}

func readinessUnknown(reason string) Grooming {
	return Grooming{Value: model.ReadyUnknown, Reason: reason}
}

type Row struct {
	Change       string               `json:"change"`
	Intent       string               `json:"intent"`
	Line         int                  `json:"line"`
	Done         bool                 `json:"done"`
	Dependencies []string             `json:"dependencies"`
	Source       Source               `json:"source"`
	SourcePath   string               `json:"sourcePath,omitempty"`
	Groomed      Grooming             `json:"-"`
	ReportState  reportState          `json:"reportState,omitempty"`
	ReportPath   string               `json:"reportPath,omitempty"`
	Report       *gate.AcceptedReport `json:"report"`
}

type Overview struct {
	Name         string
	Context      string
	ContextPath  string
	RegistryPath string
	Groomed      Grooming
	Rows         []Row
	Issues       []Issue
}

type reader struct {
	root             string
	fs               fs.FS
	sources          sourceIndex
	workspaceChecked bool
	workspace        gate.Workspace
	lookup           func(context.Context, string) (gate.Workspace, error)
}

func Names(fsys fs.FS) ([]string, error) {
	names, err := project.DirectoryNames(fsys, featuresDir)
	if err != nil {
		return nil, fmt.Errorf("прочитать список продуктовых задач: %w", err)
	}
	return names, nil
}

func Read(
	ctx context.Context, root string, fsys fs.FS, names []string,
	lookup func(context.Context, string) (gate.Workspace, error),
) ([]Overview, error) {
	features := make([]Overview, 0, len(names))
	if len(names) == 0 {
		return features, nil
	}
	sources, err := loadSources(fsys)
	if err != nil {
		return nil, err
	}
	v := reader{root: root, fs: fsys, sources: sources, lookup: lookup}
	var readErr error
	for _, name := range names {
		overview, err := v.readFeature(ctx, name)
		features = append(features, overview)
		readErr = errors.Join(readErr, err)
	}
	return features, readErr
}

func (v *reader) readFeature(ctx context.Context, name string) (Overview, error) {
	base := path.Join(featuresDir, name)
	f := Overview{Name: name, ContextPath: path.Join(base, contextFile), RegistryPath: path.Join(base, registryFile)}
	contextData, contextErr := readOptional(v.fs, f.ContextPath)
	registry, registryErr := readOptional(v.fs, f.RegistryPath)
	f.Context = string(contextData)
	f.Rows, f.Issues = ParseRegistry(registry, f.RegistryPath)
	dependencies := dependencyIssues(f.Rows, f.RegistryPath, v.sources)
	f.Issues = append(f.Issues, dependencies...)
	registryInvalid := len(f.Issues) != 0

	for _, problem := range []struct {
		path string
		err  error
	}{{f.ContextPath, contextErr}, {f.RegistryPath, registryErr}} {
		if problem.err != nil {
			f.Issues = append(f.Issues, Issue{Path: problem.path, Code: "unreadable", Message: problem.err.Error()})
		}
	}

	readErr := errors.Join(contextErr, registryErr)
	for i := range f.Rows {
		row := &f.Rows[i]
		issues, err := v.readDocuments(ctx, row, f.RegistryPath)
		f.Issues = append(f.Issues, issues...)
		if err != nil {
			if row.Groomed.Value == "" {
				row.Groomed = readinessUnknown("источник документов не удалось прочитать")
			}
			f.Issues = append(f.Issues, Issue{f.RegistryPath, row.Line, "unreadable", err.Error()})
			readErr = errors.Join(readErr, err)
		}
	}
	f.Groomed = overall(f, registryInvalid, contextErr != nil || registryErr != nil)
	return f, readErr
}

func readOptional(fsys fs.FS, file string) ([]byte, error) {
	data, err := project.ReadFile(fsys, file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("прочитать файл продуктовой задачи: %w", err)
	}
	return data, nil
}

func overall(f Overview, registryInvalid, readFailed bool) Grooming {
	if registryInvalid {
		return readinessUnknown("в реестре есть ошибки")
	}
	if readFailed {
		return readinessUnknown("часть файлов не удалось прочитать")
	}
	result := Grooming{Value: model.ReadyYes}
	for _, row := range f.Rows {
		switch row.Groomed.Value {
		case model.ReadyUnknown:
			reason := fmt.Sprintf("проработанность %q неизвестна: %s", row.Change, row.Groomed.Reason)
			return readinessUnknown(reason)
		case model.ReadyNo:
			if result.Value == model.ReadyYes {
				reason := fmt.Sprintf("нужно проработать %q: %s", row.Change, row.Groomed.Reason)
				result = readinessNo(reason)
			}
		}
	}
	if !HasContext(f.Context) {
		return readinessNo("нет общей постановки")
	}
	if len(f.Rows) == 0 {
		return readinessNo("реестр пуст")
	}
	return result
}

func HasContext(text string) bool {
	var found, paragraph bool
	mdscan.Walk([]byte(text), func(line mdscan.Line) {
		if found {
			return
		}
		visible := strings.TrimSpace(line.Text)
		switch {
		case line.Fenced || line.Comment || line.HTML || visible == "":
			found, paragraph = paragraph, false
		case contextLine.MatchString(line.Text):
			// The preceding paragraph might be a Setext heading.
			paragraph = false
		case contextTitle.MatchString(visible) || contextRef.MatchString(line.Text):
			found, paragraph = paragraph, false
		case contextList.MatchString(line.Text):
			found = paragraph || hasWords(visible)
		default:
			paragraph = paragraph || hasWords(visible)
		}
	})
	return found || paragraph
}

func hasWords(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r)
	})
}
