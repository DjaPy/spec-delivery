package checks_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func newRepo(t *testing.T) (repo vcs.Repo, dir string) {
	t.Helper()
	dir = vcstest.Init(t, map[string]string{".gitignore": "cover.out\n", "a.go": "package a\n"})
	repo, err := vcs.Open(t.Context(), dir)
	require.NoError(t, err)
	return repo, dir
}

func check(name, run string) checks.Check {
	return checks.Check{Name: name, Run: run, Timeout: time.Minute}
}

// childGone verifies that the process started by the check is gone. The child
// writes its PID to a file outside the worktree.
func childGone(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	assert.Eventually(t, func() bool {
		err := syscall.Kill(pid, 0)
		return errors.Is(err, syscall.ESRCH)
	}, 5*time.Second, 50*time.Millisecond, "потомок проверки %d жив", pid)
}

func TestExecuteRunsAllChecks(t *testing.T) {
	repo, dir := newRepo(t)
	set := []checks.Check{check("lint", "echo плохо; exit 3"), check("unit", "echo хорошо")}

	run, err := checks.Execute(t.Context(), repo, dir, checks.LevelFast, set)

	require.NoError(t, err)
	require.Len(t, run.Checks, 2)
	assert.Equal(t, checks.StateFailed, run.State)
	assert.Equal(t, checks.LevelFast, run.Level)
	assert.True(t, vcs.ValidHash(run.Tree))
	assert.Equal(t, run.Tree, run.TreeAfter)

	lint, unit := run.Checks[0], run.Checks[1]
	assert.Equal(t, checks.StateFailed, lint.State)
	assert.True(t, lint.Exited)
	assert.Equal(t, 3, lint.Exit)
	assert.Equal(t, "плохо", lint.Tail)
	assert.Equal(t, checks.StatePassed, unit.State)
	assert.Equal(t, "хорошо", unit.Tail)
	assert.False(t, run.Finished.Before(run.Started))
}

func TestExecutePassed(t *testing.T) {
	repo, dir := newRepo(t)
	set := []checks.Check{check("lint", "true"), check("unit", "echo ok >&2")}

	run, err := checks.Execute(t.Context(), repo, dir, checks.LevelFull, set)

	require.NoError(t, err)
	assert.Equal(t, checks.StatePassed, run.State)
	assert.Equal(t, "ok", run.Checks[1].Tail, "stderr попадает в тот же вывод")
}

func TestExecuteTimeoutKillsGroup(t *testing.T) {
	repo, dir := newRepo(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	slow := checks.Check{
		Name:    "slow",
		Run:     fmt.Sprintf("sleep 30 & echo $! > %s; wait", pidFile),
		Timeout: time.Second,
	}
	began := time.Now()

	run, err := checks.Execute(t.Context(), repo, dir, checks.LevelFast, []checks.Check{slow})

	require.NoError(t, err)
	assert.Less(t, time.Since(began), 10*time.Second)
	res := run.Checks[0]
	assert.Equal(t, checks.StateTimeout, res.State)
	assert.False(t, res.Exited)
	assert.Equal(t, checks.StateFailed, run.State)
	childGone(t, pidFile)
}

func TestExecuteKillsLeftoverChild(t *testing.T) {
	repo, dir := newRepo(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	run := fmt.Sprintf("sleep 30 & echo $! > %s", pidFile)
	began := time.Now()

	got, err := checks.Execute(t.Context(), repo, dir, checks.LevelFast, []checks.Check{check("bg", run)})

	require.NoError(t, err)
	assert.Less(t, time.Since(began), 10*time.Second, "фоновый потомок не держит прогон")
	assert.Equal(t, checks.StatePassed, got.State)
	childGone(t, pidFile)
}

func TestExecuteTreeChange(t *testing.T) {
	tests := []struct {
		name string
		run  string
		want checks.State
	}{
		{name: "неотслеживаемый файл", run: "echo x > note.txt", want: checks.StateInvalid},
		{name: "игнорируемый файл", run: "echo x > cover.out", want: checks.StatePassed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, dir := newRepo(t)

			run, err := checks.Execute(t.Context(), repo, dir, checks.LevelFast, []checks.Check{check("c", tt.run)})

			require.NoError(t, err)
			assert.Equal(t, tt.want, run.State)
			assert.Equal(t, tt.want == checks.StateInvalid, run.Tree != run.TreeAfter)
		})
	}
}

func TestTreeAfterRun(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		same  bool
	}{
		{name: "неотслеживаемый меняет дерево", files: map[string]string{"note.txt": "x"}, same: false},
		{name: "игнорируемый не меняет", files: map[string]string{"cover.out": "x"}, same: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, dir := newRepo(t)
			run, err := checks.Execute(t.Context(), repo, dir, checks.LevelFast, []checks.Check{check("c", "true")})
			require.NoError(t, err)
			vcstest.Write(t, dir, tt.files)

			tree, err := repo.Tree(t.Context())

			require.NoError(t, err)
			assert.Equal(t, tt.same, tree == run.Tree)
		})
	}
}

func TestTreeMatchesPostSnapshot(t *testing.T) {
	repo, dir := newRepo(t)
	vcstest.Write(t, dir, map[string]string{"a.go": "package a // шаг\n", "new.go": "package a\n"})
	post, err := repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)

	run, err := checks.Execute(t.Context(), repo, dir, checks.LevelFast, []checks.Check{check("c", "true")})

	require.NoError(t, err)
	assert.Equal(t, vcstest.Git(t, dir, "rev-parse", post+"^{tree}"), run.Tree)
}

func TestExecuteTail(t *testing.T) {
	tests := []struct {
		name     string
		run      string
		lastLine string
		lines    int
	}{
		{name: "10 000 строк", run: "seq 1 10000; exit 1", lastLine: "10000", lines: 50},
		{name: "одна длинная строка", run: "head -c 20000 /dev/zero | tr '\\0' a; exit 1", lines: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, dir := newRepo(t)

			run, err := checks.Execute(t.Context(), repo, dir, checks.LevelFast, []checks.Check{check("c", tt.run)})

			require.NoError(t, err)
			tail := run.Checks[0].Tail
			lines := strings.Split(tail, "\n")
			assert.Len(t, lines, tt.lines)
			assert.LessOrEqual(t, len(tail), 8<<10)
			if tt.lastLine != "" {
				assert.Equal(t, tt.lastLine, lines[len(lines)-1])
			}
		})
	}
}

func TestExecuteNotStarted(t *testing.T) {
	repo, dir := newRepo(t)
	missing := filepath.Join(dir, "нет-каталога")

	run, err := checks.Execute(t.Context(), repo, missing, checks.LevelFast, []checks.Check{check("c", "true")})

	require.NoError(t, err)
	assert.Equal(t, checks.StateError, run.Checks[0].State)
	assert.False(t, run.Checks[0].Exited)
	assert.Equal(t, checks.StateFailed, run.State)
}

func TestExecuteCancelled(t *testing.T) {
	repo, dir := newRepo(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	run := fmt.Sprintf("sleep 30 & echo $! > %s; wait", pidFile)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(500*time.Millisecond, cancel)
	began := time.Now()

	_, err := checks.Execute(ctx, repo, dir, checks.LevelFast, []checks.Check{check("c", run), check("next", "true")})

	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(began), 10*time.Second)
	childGone(t, pidFile)
}
