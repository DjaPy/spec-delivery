package feature

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"time"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/vcs"
)

type Source string

const (
	sourcePlanned   Source = "planned"
	sourceActive    Source = "active"
	sourceArchived  Source = "archived"
	sourceAmbiguous Source = "ambiguous"
)

type sourceIndex struct {
	active   map[string]bool
	archived map[string][]string
}

func loadSources(fsys fs.FS) (sourceIndex, error) {
	base := path.Join(project.OpenSpecDir, project.ChangesDir)
	names, err := project.DirectoryNames(fsys, base)
	if err != nil {
		return sourceIndex{}, fmt.Errorf("прочитать изменения: %w", err)
	}
	archive := path.Join(base, project.ArchiveDir)
	dates, err := project.DirectoryNames(fsys, archive)
	if err != nil {
		return sourceIndex{}, fmt.Errorf("прочитать архив: %w", err)
	}

	index := sourceIndex{active: make(map[string]bool, len(names)), archived: map[string][]string{}}
	for _, name := range names {
		if name != project.ArchiveDir {
			index.active[name] = true
		}
	}
	for _, name := range dates {
		dir := path.Join(archive, name)
		id := ArchiveChangeName(name)
		index.archived[id] = append(index.archived[id], dir)
	}
	return index, nil
}

func ArchiveChangeName(name string) string {
	const prefixLen = len(time.DateOnly)
	if len(name) > prefixLen+1 && name[prefixLen] == '-' {
		if _, err := time.Parse(time.DateOnly, name[:prefixLen]); err == nil {
			return name[prefixLen+1:]
		}
	}
	return name
}

func (s sourceIndex) state(name string) Source {
	switch {
	case s.active[name]:
		return sourceActive
	case len(s.archived[name]) == 1:
		return sourceArchived
	case len(s.archived[name]) > 1:
		return sourceAmbiguous
	default:
		return sourcePlanned
	}
}

type documentSource struct {
	fs     fs.FS
	dir    string
	prefix string
}

func (s documentSource) file(name string) string {
	file := path.Join(s.dir, name)
	if s.prefix != "" {
		return filepath.Join(s.prefix, filepath.FromSlash(file))
	}
	return file
}

func (s documentSource) read(name string) ([]byte, error) {
	data, err := project.ReadFile(s.fs, path.Join(s.dir, name))
	if err != nil {
		return nil, fmt.Errorf("прочитать %s: %w", s.file(name), err)
	}
	return data, nil
}

// readDocuments selects the worktree once for all documents in the row.
func (v *reader) readDocuments(ctx context.Context, row *Row, file string) ([]Issue, error) {
	row.Source = v.sources.state(row.Change)
	switch row.Source {
	case sourcePlanned:
		row.Groomed = readinessNo("документы изменения ещё не созданы")
		return nil, nil
	case sourceAmbiguous:
		reason := "найдено несколько архивных постановок"
		row.Groomed = readinessUnknown(reason)
		return []Issue{{file, row.Line, "ambiguous-archive", reason}}, nil
	}

	if row.Source == sourceArchived {
		source := documentSource{fs: v.fs, dir: v.sources.archived[row.Change][0]}
		return inspectSource(row, source)
	}

	active := project.ArtifactPath(row.Change, "")
	wt, err := v.workingCopy(ctx, row.Change)
	if err != nil {
		return nil, err
	}
	if wt.Root == "" {
		source := documentSource{fs: v.fs, dir: active}
		return inspectSource(row, source)
	}
	root, err := project.Open(wt.Root)
	if err != nil {
		return nil, fmt.Errorf("открыть рабочую копию %q: %w", row.Change, err)
	}
	defer root.Close()
	source := documentSource{fs: root.FS(), prefix: wt.Root, dir: path.Join(wt.Prefix, active)}
	return inspectSource(row, source)
}

func inspectSource(row *Row, source documentSource) ([]Issue, error) {
	row.SourcePath = source.file("")
	issues, readFailed := inspectDocuments(row, source)
	reportIssues, err := readReport(row, source)
	issues = append(issues, reportIssues...)
	if err != nil {
		return issues, err
	}
	if readFailed {
		return issues, fmt.Errorf("не удалось прочитать документы изменения %q", row.Change)
	}
	return issues, nil
}

func (v *reader) workingCopy(ctx context.Context, name string) (gate.DocumentWorktree, error) {
	if !v.workspaceChecked {
		workspace, err := v.lookup(ctx, v.root)
		switch {
		case err == nil:
			v.workspace = workspace
		case !errors.Is(err, vcs.ErrNotRepo) && !errors.Is(err, vcs.ErrNoGit):
			return gate.DocumentWorktree{}, fmt.Errorf("найти рабочие копии: %w", err)
		}
		v.workspaceChecked = true
	}
	if v.workspace.Scope().Key == "" {
		return gate.DocumentWorktree{}, nil
	}
	wt, err := v.workspace.DocumentWorktree(ctx, name)
	if err != nil {
		return gate.DocumentWorktree{}, fmt.Errorf("найти рабочую копию %q: %w", name, err)
	}
	return wt, nil
}

func readReport(row *Row, source documentSource) ([]Issue, error) {
	file := source.file(change.ReportFile)
	row.ReportPath = file
	data, err := source.read(change.ReportFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		row.ReportState = reportMissing
		return nil, nil
	case err != nil:
		row.ReportState = reportUnreadable
		return nil, err
	}

	summary, problem := gate.ReadAcceptedReport(data)
	if problem.Line != 0 {
		row.ReportState = reportInvalid
		return []Issue{{file, problem.Line, "invalid-report-entry", problem.Message}}, nil
	}
	row.ReportState = reportPresent
	row.Report = &summary
	return nil, nil
}
