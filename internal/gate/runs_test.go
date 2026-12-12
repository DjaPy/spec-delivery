package gate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestRunFromWorktreeIsSavedInMainTree(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"a.go": "package a // шаг\n"})
	statusBefore := vcstest.Git(t, f.main, "status", "--porcelain", "--ignored")
	ws, err := gate.Open(t.Context(), f.wt)
	require.NoError(t, err)
	repo, err := vcs.Open(t.Context(), f.wt)
	require.NoError(t, err)
	set := []checks.Check{{Name: "unit", Run: "    printf '    первая\\nвторая\\n'\ntrue", Timeout: time.Minute}}
	run, err := checks.Execute(t.Context(), repo, f.wt, checks.LevelFast, set)
	require.NoError(t, err)

	err = ws.SaveRun(run)

	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(f.state, "runs", "checks", run.Tree, "fast.yaml"))
	assert.Equal(t, statusBefore, vcstest.Git(t, f.main, "status", "--porcelain", "--ignored"))
	state, err := ws.Outcome(run.Tree, checks.LevelFast)
	require.NoError(t, err)
	assert.Equal(t, checks.StatePassed, state)
	full, err := ws.Outcome(run.Tree, checks.LevelFull)
	require.NoError(t, err)
	assert.Equal(t, checks.StateUnchecked, full)
}

func TestRunOfSameTreeIsReplaced(t *testing.T) {
	f := newStep(t)
	tree := vcstest.Git(t, f.main, "rev-parse", "HEAD^{tree}")
	now := time.Now().UTC()
	failed := checks.Run{Level: checks.LevelFast, Tree: tree, TreeAfter: tree, State: checks.StateFailed,
		Started: now, Finished: now, Checks: []checks.Result{{Name: "test", Run: "false", State: checks.StateFailed}}}
	passed := checks.Run{
		Level:     checks.LevelFast,
		Tree:      tree,
		TreeAfter: tree,
		State:     checks.StatePassed,
		Started:   now,
		Finished:  now,
		Checks:    []checks.Result{{Name: "test", Run: "true", State: checks.StatePassed, Exited: true}},
	}
	require.NoError(t, f.ws.SaveRun(failed))

	require.NoError(t, f.ws.SaveRun(passed))

	state, err := f.ws.Outcome(tree, checks.LevelFast)
	require.NoError(t, err)
	assert.Equal(t, checks.StatePassed, state)
	entries, err := os.ReadDir(filepath.Join(f.state, "runs", "checks", tree))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "fast.yaml", entries[0].Name())
}

func TestOutcomeWithoutRecord(t *testing.T) {
	f := newStep(t)
	tree := vcstest.Git(t, f.main, "rev-parse", "HEAD^{tree}")
	require.NoDirExists(t, filepath.Join(f.main, gate.StateDir))

	state, err := f.ws.Outcome(tree, checks.LevelFull)

	require.NoError(t, err)
	assert.Equal(t, checks.StateUnchecked, state)
}

func TestOutcomeRefusesCorruptRecord(t *testing.T) {
	tests := []struct {
		name   string
		record func(tree, other string) string
		want   string
	}{
		{
			name:   "отсутствуют данные прогона",
			record: func(tree, _ string) string { return "level: fast\ntree: " + tree + "\nstate: passed\n" },
			want:   "противоречивы",
		},
		{
			name: "запись называет другое дерево",
			record: func(_, other string) string {
				return "level: fast\ntree: " + other + "\nstate: passed\n"
			},
			want: "не совпадают с её местом",
		},
		{
			name: "запись называет другой набор",
			record: func(tree, _ string) string {
				return "level: full\ntree: " + tree + "\nstate: passed\n"
			},
			want: "не совпадают с её местом",
		},
		{
			name: "неизвестный итог",
			record: func(tree, _ string) string {
				return "level: fast\ntree: " + tree + "\nstate: green\n"
			},
			want: "неизвестный итог",
		},
		{
			name:   "пустой файл",
			record: func(_, _ string) string { return "" },
			want:   "не совпадают с её местом",
		},
		{
			name:   "не YAML",
			record: func(_, _ string) string { return "level: [\n" },
			want:   "не разбирается как YAML",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStep(t)
			tree := vcstest.Git(t, f.main, "rev-parse", "HEAD^{tree}")
			other := strings.Repeat("a", len(tree))
			require.NoError(t, f.ws.SaveRun(checks.Run{Level: checks.LevelFast, Tree: tree, State: checks.StatePassed}))
			record := filepath.Join("runs", "checks", tree, "fast.yaml")
			file := filepath.ToSlash(record)
			vcstest.Write(t, f.state, map[string]string{file: tt.record(tree, other)})

			_, err := f.ws.Outcome(tree, checks.LevelFast)

			var readErr project.ReadError
			require.ErrorAs(t, err, &readErr)
			assert.Equal(t, filepath.Join(f.state, record), readErr.Path)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestRunRefusesBadTree(t *testing.T) {
	f := newStep(t)

	saveErr := f.ws.SaveRun(checks.Run{Level: checks.LevelFast, Tree: "../../x", State: checks.StatePassed})
	_, outcomeErr := f.ws.Outcome("../../x", checks.LevelFast)

	require.Error(t, saveErr)
	require.Error(t, outcomeErr)
	assert.NoDirExists(t, filepath.Join(f.state, "runs"))
}
