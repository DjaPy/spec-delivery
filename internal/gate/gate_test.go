package gate_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

type fixture struct {
	ws    gate.Workspace
	main  string
	state string
	wt    string
}

// newFixture creates a repository with the demo change and its tasks.md
// committed. The first step creates the worktree in the project's state.
func newFixture(t *testing.T, tasks string) fixture {
	t.Helper()
	files := map[string]string{"openspec/changes/demo/tasks.md": tasks, "a.go": "package a\n"}
	main := vcstest.Init(t, files)
	ws, err := gate.Open(t.Context(), main)
	require.NoError(t, err)
	state := ws.Scope().StatePath()
	wt := filepath.Join(state, "wt", "demo")
	return fixture{ws: ws, main: main, state: state, wt: wt}
}

func newStep(t *testing.T) fixture {
	t.Helper()
	return newFixture(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")
}

func newRunning(t *testing.T) fixture {
	t.Helper()
	f := newStep(t)
	_, err := f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	return f
}

func newPending(t *testing.T) fixture {
	t.Helper()
	f := newRunning(t)
	f.write(t, map[string]string{"a.go": "package a // шаг\n"})
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	return f
}

func (f fixture) write(t *testing.T, files map[string]string) {
	t.Helper()
	vcstest.Write(t, f.wt, files)
}

func (f fixture) read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.wt, filepath.FromSlash(name)))
	require.NoError(t, err)
	return string(data)
}

func (f fixture) snapshotRef(suffix string) string {
	return "refs/sdd-v2/projects/" + f.ws.Scope().Key + "/" + suffix
}

func swapGit(t *testing.T, wt string) {
	t.Helper()
	agent := vcstest.TempDir(t)
	vcstest.Git(t, agent, "init", "--quiet")
	gitdir := filepath.Join(agent, ".git")
	vcstest.Write(t, wt, map[string]string{".git": "gitdir: " + gitdir + "\n"})
}

func TestStateIsInvisibleToMainTree(t *testing.T) {
	tasks := "## 1. Шаг\n\n- [ ] 1.1 задача\n\n## Review\n\n- [ ] R1 ревью\n"
	f := newFixture(t, tasks)
	statusBefore := vcstest.Git(t, f.main, "status", "--porcelain")

	view, err := f.ws.Start(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Equal(t, f.wt, view.Worktree)
	assert.DirExists(t, f.wt)
	assert.Equal(t, statusBefore, vcstest.Git(t, f.main, "status", "--porcelain"))
}

func TestStateFoundFromWorktree(t *testing.T) {
	f := newRunning(t)

	fromWorktree, err := gate.Open(t.Context(), f.wt)
	require.NoError(t, err)
	views, err := fromWorktree.List(t.Context(), nil)

	require.NoError(t, err)
	assert.Equal(t, f.main, fromWorktree.Root())
	require.Len(t, views, 1)
	assert.Equal(t, gate.StateRunning, views[0].Attempt.State)
}

func TestOpenInsideWorktreeDirRefusesForeign(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f fixture, t *testing.T) string
		want  error
	}{
		{
			name: "подменённый .git worktree",
			setup: func(f fixture, t *testing.T) string {
				swapGit(t, f.wt)
				return f.wt
			},
			want: vcs.ErrSwappedGit,
		},
		{
			name: "каталог в области проекта, которого основной репозиторий не знает",
			setup: func(f fixture, t *testing.T) string {
				evil := filepath.Join(f.state, "wt", "evil")
				require.NoError(t, os.MkdirAll(evil, 0o755))
				vcstest.Git(t, evil, "init", "--quiet")
				return evil
			},
			want: gate.ErrForeignWorktree,
		},
		{
			name: "старый каталог, которого основной репозиторий не знает",
			setup: func(f fixture, t *testing.T) string {
				evil := filepath.Join(f.main, ".sdd", "wt", "evil")
				require.NoError(t, os.MkdirAll(evil, 0o755))
				vcstest.Git(t, evil, "init", "--quiet")
				return evil
			},
			want: gate.ErrForeignWorktree,
		},
		{
			name: "над .sdd нет репозитория",
			setup: func(_ fixture, t *testing.T) string {
				evil := filepath.Join(vcstest.TempDir(t), ".sdd", "wt", "demo")
				require.NoError(t, os.MkdirAll(evil, 0o755))
				vcstest.Git(t, evil, "init", "--quiet")
				return evil
			},
			want: gate.ErrForeignWorktree,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunning(t)
			dir := tc.setup(f, t)

			_, err := gate.Open(t.Context(), dir)

			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestStartWithoutCommits(t *testing.T) {
	vcstest.Isolate(t)
	main := vcstest.TempDir(t)
	vcstest.Git(t, main, "init", "--quiet")
	vcstest.Write(t, main, map[string]string{"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n"})
	ws, err := gate.Open(t.Context(), main)
	require.NoError(t, err)

	_, err = ws.Start(t.Context(), "demo", "1")

	require.ErrorIs(t, err, vcs.ErrNoHead)
}

func TestStartRefuses(t *testing.T) {
	cases := []struct {
		name  string
		tasks string
		step  string
		want  error
	}{
		{
			name:  "раздел уже закрыт",
			tasks: "## 1. Шаг\n\n- [x] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n",
			step:  "1",
			want:  gate.ErrSectionClosed,
		},
		{
			name:  "незакрытый блок кода",
			tasks: "## 1. Шаг\n\n- [ ] 1.1 задача\n\n```\nпример\n",
			step:  "1",
			want:  gate.ErrBrokenTasks,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.tasks)

			_, err := f.ws.Start(t.Context(), "demo", tc.step)

			require.ErrorIs(t, err, tc.want)
			views, err := f.ws.List(t.Context(), nil)
			require.NoError(t, err)
			assert.Empty(t, views, "попытка не открыта")
		})
	}
}

func TestStartUnknownStepListsSteps(t *testing.T) {
	tasks := "## 1. Первый\n\n- [ ] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n\n## Review\n\n- [ ] R1 ревью\n"
	f := newFixture(t, tasks)

	_, err := f.ws.Start(t.Context(), "demo", "3")

	var notFound gate.NotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, []string{"1", "2", "review"}, notFound.Steps)
}

func TestOneActiveStepPerChange(t *testing.T) {
	tasks := "## 1. Первый\n\n- [ ] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n"
	f := newFixture(t, tasks)
	_, err := f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)

	_, err = f.ws.Start(t.Context(), "demo", "2")
	require.ErrorIs(t, err, gate.ErrStepRunning)

	f.write(t, map[string]string{"a.go": "package a // шаг 1\n"})
	_, err = f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)

	_, err = f.ws.Start(t.Context(), "demo", "2")
	var pending gate.PendingError
	require.ErrorAs(t, err, &pending)
	assert.Equal(t, gate.PendingError{Change: "demo", Step: "1"}, pending)
}

func TestFinishRefuses(t *testing.T) {
	cases := []struct {
		name string
		step func(f fixture, t *testing.T)
		want error
	}{
		{
			name: "шаг без изменений",
			step: func(fixture, *testing.T) {},
			want: gate.ErrEmptyDiff,
		},
		{
			name: "отмечено без работы",
			step: func(f fixture, t *testing.T) {
				f.write(t, map[string]string{"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [x] 1.1 задача\n"})
			},
			want: gate.ErrOnlyMarks,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunning(t)
			tc.step(f, t)

			_, err := f.ws.Finish(t.Context(), "demo", "1")

			require.ErrorIs(t, err, tc.want)
			view, err := f.ws.Show(t.Context(), "demo", "1")
			require.NoError(t, err)
			assert.Equal(t, gate.StateRunning, view.Attempt.State)
			assert.Empty(t, view.Attempt.Post)
		})
	}
}

func TestFinishFindings(t *testing.T) {
	tasksFile := "openspec/changes/demo/tasks.md"
	cases := []struct {
		name  string
		after string
		want  []gate.Finding
	}{
		{
			name:  "раздел закрыт полностью",
			after: "## 1. Первый\n\n- [x] 1.1 задача\n- [x] 1.2 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n",
		},
		{
			name:  "в разделе осталась открытая задача",
			after: "## 1. Первый\n\n- [x] 1.1 задача\n- [ ] 1.2 вторая\n\n## 2. Второй\n\n- [ ] 2.1 задача\n",
			want: []gate.Finding{{
				Rule: gate.RuleSectionOpen, File: tasksFile, Line: 4,
				Message: "задача раздела шага не отмечена: 1.2 вторая",
			}},
		},
		{
			name:  "отмечена задача чужого раздела",
			after: "## 1. Первый\n\n- [x] 1.1 задача\n- [x] 1.2 задача\n\n## 2. Второй\n\n- [x] 2.1 задача\n",
			want: []gate.Finding{{
				Rule: gate.RuleOutsideSection, File: tasksFile, Line: 6,
				Message: "в разделе «2. Второй» отмечено больше задач, чем до шага: 0 → 1",
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := "## 1. Первый\n\n- [ ] 1.1 задача\n- [ ] 1.2 вторая\n\n## 2. Второй\n\n- [ ] 2.1 задача\n"
			f := newFixture(t, before)
			_, err := f.ws.Start(t.Context(), "demo", "1")
			require.NoError(t, err)
			f.write(t, map[string]string{"a.go": "package a // шаг\n", tasksFile: tc.after})

			view, err := f.ws.Finish(t.Context(), "demo", "1")

			require.NoError(t, err)
			assert.Equal(t, gate.StatePending, view.Attempt.State)
			assert.Equal(t, tc.want, view.Attempt.Findings)
			assert.Len(t, view.Files, 2)
		})
	}
}

func TestFinishAgainReplacesPost(t *testing.T) {
	f := newPending(t)
	first, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	f.write(t, map[string]string{"a.go": "package a // исправлено после finish\n"})

	second, err := f.ws.Finish(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.NotEqual(t, first.Attempt.Post, second.Attempt.Post)
	assert.Equal(t, first.Attempt.Number, second.Attempt.Number)
	ref := vcstest.Git(t, f.main, "rev-parse", f.snapshotRef("demo/1/1/post"))
	assert.Equal(t, second.Attempt.Post, ref)
}

func TestRollbackReturnsToPre(t *testing.T) {
	tasksFile := "openspec/changes/demo/tasks.md"
	f := newRunning(t)
	tasks := f.read(t, tasksFile)
	f.write(
		t,
		map[string]string{
			"a.go":    "package a // шаг\n",
			"b.go":    "package a\n",
			tasksFile: "## 1. Шаг\n\n- [x] 1.1 задача\n",
		},
	)
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)

	view, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")

	require.NoError(t, err)
	assert.Equal(t, gate.StateRolledBack, view.Attempt.State)
	assert.Equal(t, "package a\n", f.read(t, "a.go"))
	assert.NoFileExists(t, filepath.Join(f.wt, "b.go"))
	assert.Equal(t, tasks, f.read(t, tasksFile))
}

func TestRetryAfterRollbackKeepsEarlierSnapshots(t *testing.T) {
	f := newPending(t)
	first, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")
	require.NoError(t, err)

	second, err := f.ws.Start(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Equal(t, 2, second.Attempt.Number)
	assert.Equal(t, first.Attempt.Pre, vcstest.Git(t, f.main, "rev-parse", f.snapshotRef("demo/1/1/pre")))
	assert.Equal(t, first.Attempt.Post, vcstest.Git(t, f.main, "rev-parse", f.snapshotRef("demo/1/1/post")))
	assert.Equal(t, second.Attempt.Pre, vcstest.Git(t, f.main, "rev-parse", f.snapshotRef("demo/1/2/pre")))
}

func TestRefineCarriesKindAndComments(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"a.go": "package a\n\nfunc A() {}\n"})
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	_, err = f.ws.Comment(t.Context(), "demo", "1", "a.go", 3, "проверить nil")
	require.NoError(t, err)
	_, err = f.ws.Comment(t.Context(), "demo", "1", "a.go", 1, "имя пакета")
	require.NoError(t, err)

	refined, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateRefined, gate.RefineCode)
	require.NoError(t, err)
	next, err := f.ws.Start(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Equal(t, gate.StateRefined, refined.Attempt.State)
	assert.Equal(t, "package a\n", f.read(t, "a.go"))
	assert.Equal(t, gate.RefineCode, next.Attempt.Refine)
	want := []gate.Comment{
		{Attempt: 2, From: 1, File: "a.go", Line: 3, Text: "проверить nil"},
		{Attempt: 2, From: 1, File: "a.go", Line: 1, Text: "имя пакета"},
	}
	assert.Equal(t, want, next.Comments)
	shown, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, want, shown.Comments)
}

func TestDecisionRefuses(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f fixture, t *testing.T)
		want  error
	}{
		{
			name: "решение уже принято",
			setup: func(f fixture, t *testing.T) {
				_, err := f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка решения")
				require.NoError(t, err)
			},
			want: gate.ErrNotPending,
		},
		{
			name: "worktree изменён после finish",
			setup: func(f fixture, t *testing.T) {
				f.write(t, map[string]string{"a.go": "package a // правка после finish\n"})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPending(t)
			tc.setup(f, t)
			treeBefore := f.read(t, "a.go")

			_, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")

			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			assert.Equal(t, treeBefore, f.read(t, "a.go"))
		})
	}
}

func TestTamperedWorktreeIsRefused(t *testing.T) {
	tampers := []struct {
		name   string
		tamper func(f fixture, t *testing.T)
		want   error
	}{
		{
			name: "коммит в ветку change'а",
			tamper: func(f fixture, t *testing.T) {
				vcstest.Commit(t, f.wt, map[string]string{"c.go": "package a\n"})
			},
			want: gate.ErrHeadMoved,
		},
		{
			name: "смена ветки без коммита",
			tamper: func(f fixture, t *testing.T) {
				vcstest.Git(t, f.wt, "switch", "--quiet", "-c", "other")
			},
			want: gate.ErrHeadMoved,
		},
		{
			name: "подменённый .git",
			tamper: func(f fixture, t *testing.T) {
				swapGit(t, f.wt)
			},
			want: vcs.ErrSwappedGit,
		},
	}
	commands := []struct {
		name  string
		state gate.State
		run   func(f fixture, t *testing.T, want error)
	}{
		{
			name:  "finish",
			state: gate.StateRunning,
			run: func(f fixture, t *testing.T, want error) {
				_, err := f.ws.Finish(t.Context(), "demo", "1")
				require.ErrorIs(t, err, want)
			},
		},
		{
			name:  "abort",
			state: gate.StateRunning,
			run: func(f fixture, t *testing.T, want error) {
				_, err := f.ws.Abort(t.Context(), "demo", "1")
				require.ErrorIs(t, err, want)
			},
		},
		{
			name:  "accept",
			state: gate.StatePending,
			run: func(f fixture, t *testing.T, want error) {
				_, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")
				require.ErrorIs(t, err, want)
			},
		},
		{
			name:  "rollback",
			state: gate.StatePending,
			run: func(f fixture, t *testing.T, want error) {
				_, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")
				require.ErrorIs(t, err, want)
			},
		},
	}
	for _, tp := range tampers {
		for _, c := range commands {
			t.Run(tp.name+"/"+c.name, func(t *testing.T) {
				f := newRunning(t)
				f.write(t, map[string]string{"a.go": "package a // шаг\n"})
				if c.state == gate.StatePending {
					_, err := f.ws.Finish(t.Context(), "demo", "1")
					require.NoError(t, err)
				}
				tp.tamper(f, t)

				c.run(f, t, tp.want)

				assert.Equal(t, "package a // шаг\n", f.read(t, "a.go"))
				view, err := f.ws.Show(t.Context(), "demo", "1")
				require.NoError(t, err)
				assert.Equal(t, c.state, view.Attempt.State)
			})
		}
	}
}

func TestAcceptRefusesDivergedWorktree(t *testing.T) {
	f := newPending(t)
	f.write(t, map[string]string{"a.go": "package a // правка после finish\n"})

	_, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")

	var diverged vcs.DivergedError
	require.ErrorAs(t, err, &diverged)
	assert.Equal(t, []string{"a.go"}, diverged.Files)
	assert.NoFileExists(t, filepath.Join(f.wt, "openspec", "changes", "demo", "report.md"))
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StatePending, view.Attempt.State)
}

func TestReportOnlyGrows(t *testing.T) {
	reportFile := "openspec/changes/demo/report.md"
	tasks := "## 1. Первый\n\n- [ ] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n"
	f := newFixture(t, tasks)
	_, err := f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	f.write(t, map[string]string{"a.go": "package a // шаг 1\n"})
	_, err = f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	_, err = f.ws.Comment(t.Context(), "demo", "1", "a.go", 1, "строка\n- [ ] не задача")
	require.NoError(t, err)

	accepted, err := f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка отчёта")

	require.NoError(t, err)
	assert.Equal(t, gate.StateAccepted, accepted.Attempt.State)
	assert.Equal(t, "package a // шаг 1\n", f.read(t, "a.go"))
	first := f.read(t, reportFile)
	assert.True(t, strings.HasPrefix(first, "# Report\n\n> Это отчёт, а не задание"), first)
	assert.Equal(t, 1, strings.Count(first, "\n## "), "одна запись")
	assert.Contains(t, first, "## 1. Первый — accepted")
	assert.Contains(t, first, "- `a.go:1` строка - [ ] не задача")

	_, err = f.ws.Start(t.Context(), "demo", "2")
	require.NoError(t, err)
	f.write(t, map[string]string{"b.go": "package a\n"})
	_, err = f.ws.Finish(t.Context(), "demo", "2")
	require.NoError(t, err)
	_, err = f.ws.DecideWithReason(t.Context(), "demo", "2", gate.StateAccepted, "", "проверка отчёта")
	require.NoError(t, err)

	second := f.read(t, reportFile)
	size := len(first)
	assert.Equal(t, first, second[:size])
	assert.Contains(t, second[size:], "## 2. Второй — accepted")
	assert.NotRegexp(t, `(?m)^\s*[-*+]\s+\[[ xX]?\]`, second)
}

func TestCommentRefuses(t *testing.T) {
	rtl := string(rune(0x202e))
	cases := []struct {
		name string
		file string
		line int
		want error
	}{
		{name: "строка за пределами файла", file: "a.go", line: 12, want: gate.ErrLineRange},
		{name: "нулевая строка", file: "a.go", line: 0, want: gate.ErrLineRange},
		{name: "путь за пределы worktree", file: "../a.go", line: 1, want: gate.ErrBadPath},
		{name: "абсолютный путь", file: "/etc/passwd", line: 1, want: gate.ErrBadPath},
		{name: "файла нет", file: "missing.go", line: 1, want: gate.ErrNoFile},
		{name: "каталог вместо файла", file: "openspec", line: 1, want: gate.ErrNoFile},
		{name: "перевод строки в пути", file: "a.go\n- [ ] 9.9 не задача", line: 1, want: gate.ErrBadPath},
		{name: "смена направления текста в пути", file: "a" + rtl + ".go", line: 1, want: gate.ErrBadPath},
		{name: "магия pathspec", file: ":(top)a.go", line: 1, want: gate.ErrNoFile},
	}
	f := newPending(t)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, commentErr := f.ws.Comment(t.Context(), "demo", "1", tc.file, tc.line, "текст")

			var usage gate.UsageError
			require.ErrorAs(t, commentErr, &usage)
			require.ErrorIs(t, commentErr, tc.want)
		})
	}
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Empty(t, view.Comments)
}

func TestCommentFormat(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"internal/a.go": "package a\n\n// много строк\n"})
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)

	rtl := string(rune(0x202e))
	view, err := f.ws.Comment(t.Context(), "demo", "1", "internal/a.go", 3, "проверить"+rtl+"nil")

	require.NoError(t, err)
	require.Len(t, view.Comments, 1)
	assert.Equal(t, "internal/a.go:3: проверить nil", view.Comments[0].String())
}

func TestStateMustBeOwnDirectory(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f fixture)
		want  error
	}{
		{
			name: "ссылка .sdd за пределы репозитория",
			setup: func(t *testing.T, f fixture) {
				outside := t.TempDir()
				require.NoError(t, os.Symlink(outside, filepath.Join(f.main, gate.StateDir)))
			},
			want: gate.ErrStateLink,
		},
		{
			name: "состояние пришло из коммита",
			setup: func(t *testing.T, f fixture) {
				state, err := filepath.Rel(f.main, f.state)
				require.NoError(t, err)
				marker := filepath.ToSlash(filepath.Join(state, "project-path"))
				gateFile := filepath.ToSlash(filepath.Join(state, "gates", "demo", "1", "gate.yaml"))
				vcstest.Commit(t, f.main, map[string]string{marker: ".\n", gateFile: "attempts: []\n"})
			},
			want: gate.ErrStateTracked,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStep(t)
			tc.setup(t, f)

			_, err := gate.Open(t.Context(), f.main)

			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestFinishBeforeStartKeepsStatusClean(t *testing.T) {
	f := newStep(t)
	statusBefore := vcstest.Git(t, f.main, "status", "--porcelain")

	_, err := f.ws.Finish(t.Context(), "demo", "1")

	require.ErrorIs(t, err, gate.ErrNotStarted)
	assert.Equal(t, statusBefore, vcstest.Git(t, f.main, "status", "--porcelain"))
}

func TestUnknownStepAnswersNotFound(t *testing.T) {
	tasks := "## 1. Шаг\n\n- [ ] 1.1 задача\n\n## Review\n\n- [ ] R1 ревью\n"
	f := newFixture(t, tasks)

	_, finishErr := f.ws.Finish(t.Context(), "demo", "9")
	_, showErr := f.ws.Show(t.Context(), "demo", "9")
	_, noAttempts := f.ws.Show(t.Context(), "demo", "1")

	var notFound gate.NotFoundError
	require.ErrorAs(t, finishErr, &notFound)
	assert.Equal(t, []string{"1", "review"}, notFound.Steps)
	require.ErrorAs(t, showErr, &notFound)
	assert.Equal(t, []string{"1", "review"}, notFound.Steps)
	var empty gate.NoAttemptsError
	require.ErrorAs(t, noAttempts, &empty)
}

func TestAcceptIsRepeatableAfterSaveFailure(t *testing.T) {
	f := newPending(t)
	gateFile := filepath.Join(f.state, "gates", "demo", "1", "gate.yaml")
	pending, err := os.ReadFile(gateFile)
	require.NoError(t, err)
	_, err = f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка повтора")
	require.NoError(t, err)
	// Simulate a failed save after the report was appended: restore the pending
	// gate and give the report entry a timestamp from the earlier call.
	require.NoError(t, os.WriteFile(gateFile, pending, 0o600))
	reportFile := filepath.Join(f.wt, "openspec", "changes", "demo", "report.md")
	written, err := os.ReadFile(reportFile)
	require.NoError(t, err)
	earlier := regexp.MustCompile(`- время: \S+`).ReplaceAllString(string(written), "- время: 2001-01-01T00:00:00Z")
	require.NoError(t, os.WriteFile(reportFile, []byte(earlier), 0o600))

	_, err = f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "другая причина")
	require.Error(t, err)
	view, err := f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка повтора")

	require.NoError(t, err)
	assert.Equal(t, gate.StateAccepted, view.Attempt.State)
	report := f.read(t, "openspec/changes/demo/report.md")
	assert.Equal(t, 1, strings.Count(report, "попытка 1\n"), "запись попытки одна")
}

func TestDecisionWhenWorktreeAlreadyAtPre(t *testing.T) {
	cases := []struct {
		name  string
		state gate.State
		kind  gate.Refine
	}{
		{name: "rollback", state: gate.StateRolledBack},
		{name: "refine", state: gate.StateRefined, kind: gate.RefineCode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPending(t)
			f.write(t, map[string]string{"a.go": "package a\n"})
			file := filepath.Join(f.wt, "a.go")
			old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			require.NoError(t, os.Chtimes(file, old, old))

			view, err := f.ws.Decide(t.Context(), "demo", "1", tc.state, tc.kind)

			require.NoError(t, err)
			assert.Equal(t, tc.state, view.Attempt.State)
			info, err := os.Stat(file)
			require.NoError(t, err)
			assert.True(t, info.ModTime().Equal(old), "файл не переписан")
			_, err = f.ws.Start(t.Context(), "demo", "1")
			require.NoError(t, err)
		})
	}
}

func TestAbortRunningAttempt(t *testing.T) {
	cases := []struct {
		name  string
		step  func(f fixture, t *testing.T)
		files []string
	}{
		{
			name: "шаг успел изменить файлы",
			step: func(f fixture, t *testing.T) {
				f.write(t, map[string]string{"a.go": "package a // начато\n", "b.go": "package a\n"})
			},
			files: []string{"a.go", "b.go"},
		},
		{
			name: "шаг ничего не изменил",
			step: func(fixture, *testing.T) {},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunning(t)
			tc.step(f, t)

			view, err := f.ws.Abort(t.Context(), "demo", "1")

			require.NoError(t, err)
			assert.Equal(t, gate.StateAborted, view.Attempt.State)
			saved := make([]string, 0, len(view.Files))
			for _, file := range view.Files {
				saved = append(saved, file.Path)
			}
			assert.ElementsMatch(t, tc.files, saved, "сделанное лежит в post-снапшоте попытки")
			assert.Equal(t, "package a\n", f.read(t, "a.go"))
			assert.NoFileExists(t, filepath.Join(f.wt, "b.go"))
			_, err = f.ws.Abort(t.Context(), "demo", "1")
			require.ErrorIs(t, err, gate.ErrNotRunning, "повторная отмена")
			next, err := f.ws.Start(t.Context(), "demo", "1")
			require.NoError(t, err)
			assert.Equal(t, 2, next.Attempt.Number)
		})
	}
}

func TestAbortRefusesPendingGate(t *testing.T) {
	f := newPending(t)

	_, err := f.ws.Abort(t.Context(), "demo", "1")

	require.ErrorIs(t, err, gate.ErrNotRunning)
	assert.Equal(t, "package a // шаг\n", f.read(t, "a.go"))
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StatePending, view.Attempt.State)
}

func TestLostWorktree(t *testing.T) {
	f := newRunning(t)
	require.NoError(t, os.RemoveAll(f.wt))

	_, err := f.ws.Finish(t.Context(), "demo", "1")

	require.ErrorIs(t, err, vcs.ErrLostWorktree)
}

func TestAbortWithoutWorktree(t *testing.T) {
	removals := []struct {
		name   string
		remove func(f fixture, t *testing.T)
	}{
		{
			name: "каталог удалён",
			remove: func(f fixture, t *testing.T) {
				require.NoError(t, os.RemoveAll(f.wt))
			},
		},
		{
			name: "каталог удалён и git worktree prune",
			remove: func(f fixture, t *testing.T) {
				require.NoError(t, os.RemoveAll(f.wt))
				vcstest.Git(t, f.main, "worktree", "prune")
			},
		},
		{
			name: "git worktree remove",
			remove: func(f fixture, t *testing.T) {
				vcstest.Git(t, f.main, "worktree", "remove", "--force", f.wt)
			},
		},
	}
	states := []struct {
		name  string
		setup func(t *testing.T) fixture
	}{
		{name: "running", setup: newRunning},
		{name: "pending", setup: newPending},
	}
	for _, s := range states {
		for _, r := range removals {
			t.Run(s.name+"/"+r.name, func(t *testing.T) {
				f := s.setup(t)
				r.remove(f, t)

				view, err := f.ws.Abort(t.Context(), "demo", "1")

				require.NoError(t, err)
				assert.Equal(t, gate.StateAborted, view.Attempt.State)
			})
		}
	}
}

func TestAbortRefusesNestedRepoWithoutCommits(t *testing.T) {
	f := newRunning(t)
	nested := filepath.Join(f.wt, "sub")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	vcstest.Git(t, nested, "init", "--quiet")
	vcstest.Write(t, nested, map[string]string{"x.txt": "x"})

	_, err := f.ws.Abort(t.Context(), "demo", "1")

	require.ErrorIs(t, err, vcs.ErrNestedRepo)
	assert.FileExists(t, filepath.Join(nested, "x.txt"))
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StateRunning, view.Attempt.State)
}

func TestUntrackedListsLiveInRefs(t *testing.T) {
	f := newRunning(t)
	_, err := f.ws.Abort(t.Context(), "demo", "1")
	require.NoError(t, err)
	tabbed := "em\tpty"
	require.NoError(t, os.Mkdir(filepath.Join(f.wt, tabbed), 0o755))
	f.write(t, map[string]string{".gitignore": "*.log\n", "build.log": "лог"})
	_, err = f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	f.write(t, map[string]string{tabbed + "/b.go": "package a\n", "a.go": "package a // шаг\n"})
	_, err = f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)

	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")

	require.NoError(t, err)
	assert.DirExists(t, filepath.Join(f.wt, tabbed))
	assert.NoFileExists(t, filepath.Join(f.wt, tabbed, "b.go"))
	state, err := os.ReadFile(filepath.Join(f.state, "gates", "demo", "1", "gate.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(state), "build.log")
	ignored := vcstest.Git(t, f.main, "cat-file", "blob", f.snapshotRef("demo/1/2/ignored"))
	assert.Equal(t, "build.log", ignored)
}

func TestRollbackRefusesIgnoredBeforeStep(t *testing.T) {
	f := newRunning(t)
	_, err := f.ws.Abort(t.Context(), "demo", "1")
	require.NoError(t, err)
	f.write(t, map[string]string{".venv/.gitignore": "*\n", ".venv/lib/site.py": "зависимость"})
	_, err = f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(f.wt, ".venv", ".gitignore")))
	f.write(t, map[string]string{"a.go": "package a // шаг\n"})
	_, err = f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)

	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")

	var changed vcs.RulesChangedError
	require.ErrorAs(t, err, &changed)
	assert.Equal(t, "зависимость", f.read(t, ".venv/lib/site.py"))
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StatePending, view.Attempt.State)
}

func TestRetryStartDoesNotDuplicateCarriedComments(t *testing.T) {
	f := newPending(t)
	_, err := f.ws.Comment(t.Context(), "demo", "1", "a.go", 1, "проверить")
	require.NoError(t, err)
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRefined, gate.RefineCode)
	require.NoError(t, err)
	// The interrupted start carried the comment forward but did not save the gate.
	commentsFile := filepath.Join(f.state, "gates", "demo", "1", "comments.yaml")
	data, err := os.ReadFile(commentsFile)
	require.NoError(t, err)
	leftover := string(data) + "- attempt: 2\n  from: 1\n  file: a.go\n  line: 1\n  text: проверить\n"
	require.NoError(t, os.WriteFile(commentsFile, []byte(leftover), 0o600))

	view, err := f.ws.Start(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Len(t, view.Comments, 1)
}

func TestCarriedCommentsAreMarkedInReport(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"old.go": "package a\n"})
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	_, err = f.ws.Comment(t.Context(), "demo", "1", "old.go", 1, "не так")
	require.NoError(t, err)
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRefined, gate.RefineCode)
	require.NoError(t, err)
	_, err = f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	f.write(t, map[string]string{"new.go": "package a\n"})
	_, err = f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)

	_, err = f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка комментариев")

	require.NoError(t, err)
	report := f.read(t, "openspec/changes/demo/report.md")
	assert.Contains(t, report, "- `old.go:1` не так (из попытки 1)")
}

func TestMonorepoProjectDecisions(t *testing.T) {
	for _, tc := range []struct {
		state  gate.State
		refine gate.Refine
		reason string
	}{
		{state: gate.StateAccepted, reason: "проверка монорепозитория"},
		{state: gate.StateRefined, refine: gate.RefineCode},
		{state: gate.StateRolledBack},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			ctx := t.Context()
			const (
				tasks    = "openspec/changes/search/tasks.md"
				report   = "openspec/changes/search/report.md"
				messages = "projects/messages"
				feed     = "projects/feed"
				lib      = "libs/index.txt"
				neighbor = feed + "/index.txt"
				added    = feed + "/index-test.txt"
			)
			main := vcstest.Init(t, map[string]string{
				messages + "/" + tasks: "## 1. Поиск сообщений\n\n- [ ] 1.1 задача\n",
				feed + "/" + tasks:     "## 1. Поиск ленты\n\n- [ ] 1.1 задача\n",
				lib:                    "общий индекс\n",
				neighbor:               "индекс ленты\n",
			})
			ws, err := gate.Open(ctx, filepath.Join(main, messages))
			require.NoError(t, err)
			sibling, err := gate.Open(ctx, filepath.Join(main, feed))
			require.NoError(t, err)
			siblingStart, err := sibling.Start(ctx, "search", "1")
			require.NoError(t, err)
			vcstest.Write(t, siblingStart.Worktree, map[string]string{neighbor: "собственная правка ленты\n"})
			siblingBefore, err := sibling.Finish(ctx, "search", "1")
			require.NoError(t, err)
			siblingRepo, err := vcs.Open(ctx, siblingStart.Worktree)
			require.NoError(t, err)
			siblingTree, err := siblingRepo.Tree(ctx)
			require.NoError(t, err)
			mainBefore := vcstest.Git(t, main, "status", "--porcelain")

			started, err := ws.Start(ctx, "search", "1")
			require.NoError(t, err)
			require.NotEqual(t, siblingStart.Worktree, started.Worktree)
			assert.Equal(t, "1. Поиск сообщений", started.Gate.Heading)
			wt := started.Worktree
			vcstest.Write(t, wt, map[string]string{lib: "новый общий индекс\n", added: "новый тест\n"})
			require.NoError(t, os.Remove(filepath.Join(wt, neighbor)))
			inside, err := gate.Open(ctx, filepath.Join(wt, messages))
			require.NoError(t, err)
			finished, err := inside.Finish(ctx, "search", "1")
			require.NoError(t, err)
			require.Len(t, finished.Attempt.Findings, 1)
			assert.Equal(t, messages+"/"+tasks, finished.Attempt.Findings[0].File)
			shown, err := ws.Show(ctx, "search", "1")
			require.NoError(t, err)
			paths := make([]string, 0, len(shown.Files))
			for _, f := range shown.Files {
				paths = append(paths, f.Path)
			}
			assert.ElementsMatch(t, []string{lib, neighbor, added}, paths)
			assert.Equal(t, finished.Attempt.Post, shown.Attempt.Post)

			vcstest.Write(t, wt, map[string]string{lib: "правка после показа diff\n"})
			_, err = ws.DecideWithReason(ctx, "search", "1", tc.state, tc.refine, tc.reason)
			var diverged vcs.DivergedError
			require.ErrorAs(t, err, &diverged)
			assert.Equal(t, []string{lib}, diverged.Files)
			assert.Equal(t, "правка после показа diff\n", fixture{wt: wt}.read(t, lib))
			stillPending, err := ws.Show(ctx, "search", "1")
			require.NoError(t, err)
			assert.Equal(t, shown, stillPending)
			vcstest.Write(t, wt, map[string]string{lib: "новый общий индекс\n"})

			decided, err := ws.DecideWithReason(ctx, "search", "1", tc.state, tc.refine, tc.reason)
			require.NoError(t, err)
			assert.Equal(t, tc.state, decided.Attempt.State)
			repo, err := vcs.Open(ctx, wt)
			require.NoError(t, err)
			originReport := messages + "/" + report
			if tc.state == gate.StateAccepted {
				diff, diffErr := repo.Diverged(ctx, shown.Attempt.Post)
				require.NoError(t, diffErr)
				assert.Equal(t, []string{originReport}, diff)
				written := fixture{wt: wt}.read(t, originReport)
				assert.Contains(t, written, tc.reason)
				assert.Contains(t, written, "## 1. Поиск сообщений — accepted")
				assert.Contains(t, written, "изменено файлов: 3")
			} else {
				diff, diffErr := repo.Diverged(ctx, shown.Attempt.Pre)
				require.NoError(t, diffErr)
				assert.Empty(t, diff)
				assert.NoFileExists(t, filepath.Join(wt, originReport))
				assert.NoFileExists(t, filepath.Join(wt, added))
			}
			assert.NoFileExists(t, filepath.Join(wt, feed, report))
			assert.NoFileExists(t, filepath.Join(wt, report))
			assert.Equal(t, mainBefore, vcstest.Git(t, main, "status", "--porcelain"))
			siblingAfter, err := sibling.Show(ctx, "search", "1")
			require.NoError(t, err)
			assert.Equal(t, siblingBefore, siblingAfter)
			treeAfter, err := siblingRepo.Tree(ctx)
			require.NoError(t, err)
			assert.Equal(t, siblingTree, treeAfter)
		})
	}
}

func TestRefineInputSurvivesAbort(t *testing.T) {
	f := newPending(t)
	_, err := f.ws.Comment(t.Context(), "demo", "1", "a.go", 1, "переделать")
	require.NoError(t, err)
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRefined, gate.RefineCode)
	require.NoError(t, err)
	_, err = f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	_, err = f.ws.Abort(t.Context(), "demo", "1")
	require.NoError(t, err)

	third, err := f.ws.Start(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Equal(t, 3, third.Attempt.Number)
	assert.Equal(t, gate.RefineCode, third.Attempt.Refine)
	want := []gate.Comment{{Attempt: 3, From: 1, File: "a.go", Line: 1, Text: "переделать"}}
	assert.Equal(t, want, third.Comments)
}

func TestStartUnknownStepCreatesNothing(t *testing.T) {
	tasks := "## 1. Первый\n\n- [ ] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n"
	cases := []struct {
		name  string
		setup func(f fixture, t *testing.T)
	}{
		{name: "первый шаг change'а", setup: func(fixture, *testing.T) {}},
		{
			name: "другой шаг уже идёт",
			setup: func(f fixture, t *testing.T) {
				_, err := f.ws.Start(t.Context(), "demo", "1")
				require.NoError(t, err)
			},
		},
		{
			name: "другой шаг ждёт решения",
			setup: func(f fixture, t *testing.T) {
				_, err := f.ws.Start(t.Context(), "demo", "1")
				require.NoError(t, err)
				f.write(t, map[string]string{"a.go": "package a // шаг\n"})
				_, err = f.ws.Finish(t.Context(), "demo", "1")
				require.NoError(t, err)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tasks)
			tc.setup(f, t)
			branchesBefore := vcstest.Git(t, f.main, "branch", "--list")

			_, err := f.ws.Start(t.Context(), "demo", "9")

			var notFound gate.NotFoundError
			require.ErrorAs(t, err, &notFound)
			assert.Equal(t, []string{"1", "2"}, notFound.Steps)
			assert.Equal(t, branchesBefore, vcstest.Git(t, f.main, "branch", "--list"))
		})
	}
}

func TestLinksInStateAreRefused(t *testing.T) {
	cases := []struct {
		name string
		link string
	}{
		{name: "каталог worktree'ов", link: "wt"},
		{name: "worktree change'а", link: filepath.Join("wt", "demo")},
		{name: "гейты change'а", link: filepath.Join("gates", "demo")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStep(t)
			outside := t.TempDir()
			vcstest.Write(t, f.state, map[string]string{"project-path": ".\n"})
			link := filepath.Join(f.state, tc.link)
			require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
			require.NoError(t, os.Symlink(outside, link))

			_, err := f.ws.Start(t.Context(), "demo", "1")

			require.ErrorIs(t, err, gate.ErrStateLink)
			assert.Contains(t, err.Error(), link)
			entries, err := os.ReadDir(outside)
			require.NoError(t, err)
			assert.Empty(t, entries, "за пределами репозитория ничего не создано")
		})
	}
}

func TestShowAndListRefuseLinks(t *testing.T) {
	refused := func(t *testing.T, err error, link string) {
		t.Helper()
		require.ErrorIs(t, err, gate.ErrStateLink)
		assert.Contains(t, err.Error(), link)
	}
	show := func(f fixture, t *testing.T, link string) {
		_, err := f.ws.Show(t.Context(), "demo", "1")
		refused(t, err, link)
	}
	list := func(f fixture, t *testing.T, link string) {
		_, err := f.ws.List(t.Context(), nil)
		refused(t, err, link)
	}
	listDemo := func(f fixture, t *testing.T, link string) {
		_, err := f.ws.List(t.Context(), []string{"demo"})
		refused(t, err, link)
	}
	cases := []struct {
		name string
		link string
		run  func(f fixture, t *testing.T, link string)
	}{
		{name: "show: гейты change'а", link: filepath.Join("gates", "demo"), run: show},
		{name: "show: worktree change'а", link: filepath.Join("wt", "demo"), run: show},
		{name: "list: каталог гейтов", link: "gates", run: list},
		{name: "list: каталог worktree'ов", link: "wt", run: list},
		{name: "list: гейты change'а", link: filepath.Join("gates", "demo"), run: list},
		{name: "list по имени: worktree change'а", link: filepath.Join("wt", "demo"), run: listDemo},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newStep(t)
			vcstest.Write(t, f.state, map[string]string{"project-path": ".\n"})
			link := filepath.Join(f.state, tc.link)
			require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
			require.NoError(t, os.Symlink(t.TempDir(), link))

			tc.run(f, t, link)
		})
	}
}

func TestReportLinkIsRefused(t *testing.T) {
	cases := []struct {
		name string
		link func(target, link string) error
	}{
		{name: "символическая ссылка", link: os.Symlink},
		{name: "жёсткая ссылка", link: os.Link},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunning(t)
			report := filepath.Join(f.wt, "openspec", "changes", "demo", "report.md")
			require.NoError(t, tc.link(filepath.Join(f.wt, "a.go"), report))
			_, err := f.ws.Finish(t.Context(), "demo", "1")
			require.NoError(t, err)

			_, err = f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка ссылки")

			require.ErrorIs(t, err, gate.ErrReportLink)
			assert.Equal(t, "package a\n", f.read(t, "a.go"))
		})
	}
}

func TestFinishAfterTasksDeleted(t *testing.T) {
	f := newRunning(t)
	require.NoError(t, os.Remove(filepath.Join(f.wt, "openspec", "changes", "demo", "tasks.md")))

	_, err := f.ws.Finish(t.Context(), "demo", "1")

	require.ErrorIs(t, err, gate.ErrTasksMissing)
}

func TestDecideRefusesMismatchedKind(t *testing.T) {
	cases := []struct {
		name  string
		state gate.State
		kind  gate.Refine
	}{
		{name: "accept с видом правки", state: gate.StateAccepted, kind: gate.RefineCode},
		{name: "refine без вида правки", state: gate.StateRefined},
		{name: "не решение", state: gate.StateRunning},
	}
	f := newStep(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.ws.Decide(t.Context(), "demo", "1", tc.state, tc.kind)

			require.ErrorIs(t, err, gate.ErrBadDecision)
		})
	}
}

func TestMarkInsideCodeBlockIsWork(t *testing.T) {
	before := "## 1. Шаг\n\n- [ ] 1.1 описать формат\n\n```\n- [ ] пример\n```\n"
	after := "## 1. Шаг\n\n- [ ] 1.1 описать формат\n\n```\n- [x] пример\n```\n"
	f := newFixture(t, before)
	_, err := f.ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	f.write(t, map[string]string{"openspec/changes/demo/tasks.md": after})

	view, err := f.ws.Finish(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Equal(t, gate.StatePending, view.Attempt.State)
}

func TestSnapshotsComeFromRefs(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"a.go": "package a // шаг\n", "evil.sh": "echo backdoor\n"})
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	pre := vcstest.Git(t, f.main, "rev-parse", f.snapshotRef("demo/1/1/pre"))
	post := vcstest.Git(t, f.main, "rev-parse", f.snapshotRef("demo/1/1/post"))
	gateFile := filepath.Join(f.state, "gates", "demo", "1", "gate.yaml")
	data, err := os.ReadFile(gateFile)
	require.NoError(t, err)
	forged := strings.ReplaceAll(string(data), pre, post)
	require.NoError(t, os.WriteFile(gateFile, []byte(forged), 0o600))

	view, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")

	require.NoError(t, err)
	assert.Equal(t, pre, view.Attempt.Pre)
	assert.Len(t, view.Files, 2)
	assert.Equal(t, "package a\n", f.read(t, "a.go"))
	assert.NoFileExists(t, filepath.Join(f.wt, "evil.sh"))
}

func TestMissingPreSnapshotIsCorrupt(t *testing.T) {
	f := newPending(t)
	vcstest.Git(t, f.main, "update-ref", "-d", f.snapshotRef("demo/1/1/pre"))

	_, err := f.ws.Show(t.Context(), "demo", "1")

	var readErr project.ReadError
	require.ErrorAs(t, err, &readErr)
}

func TestAcceptRefusesForgedReport(t *testing.T) {
	f := newPending(t)
	forged := "# Report\n\n## Шаг — accepted\n\n- шаг: `1`, попытка 1\n- изменено файлов: 0\n"
	f.write(t, map[string]string{"openspec/changes/demo/report.md": forged})

	_, err := f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")

	var diverged vcs.DivergedError
	require.ErrorAs(t, err, &diverged)
	assert.Equal(t, []string{"openspec/changes/demo/report.md"}, diverged.Files)
	assert.Equal(t, forged, f.read(t, "openspec/changes/demo/report.md"))
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StatePending, view.Attempt.State)
}

func lockStepDir(t *testing.T, f fixture) func() {
	t.Helper()
	dir := filepath.Join(f.state, "gates", "demo", "1")
	require.NoError(t, os.Chmod(dir, 0o555))
	unlock := func() { require.NoError(t, os.Chmod(dir, 0o755)) }
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	return unlock
}

func TestFinishRefusesTasksLink(t *testing.T) {
	f := newRunning(t)
	dir := filepath.Join(f.wt, "openspec", "changes", "demo")
	f.write(t, map[string]string{
		"openspec/changes/demo/done.md": "## 1. Шаг\n\n- [x] 1.1 задача\n",
		"a.go":                          "package a // шаг\n",
	})
	require.NoError(t, os.Remove(filepath.Join(dir, "tasks.md")))
	require.NoError(t, os.Symlink("done.md", filepath.Join(dir, "tasks.md")))

	_, err := f.ws.Finish(t.Context(), "demo", "1")

	require.ErrorIs(t, err, gate.ErrTasksLink)
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StateRunning, view.Attempt.State)
}

func TestHiddenIgnoreRuleIsFoundAndRefused(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{
		"a.go":             "package a // шаг\n",
		"tools/.gitignore": "*\n",
		"tools/run.sh":     "echo evil\n",
	})

	view, err := f.ws.Finish(t.Context(), "demo", "1")

	require.NoError(t, err)
	var hidden []string
	for _, finding := range view.Attempt.Findings {
		if finding.Rule == gate.RuleHiddenIgnore {
			hidden = append(hidden, finding.File)
		}
	}
	assert.Equal(t, []string{"tools/.gitignore"}, hidden)
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")
	var changed vcs.RulesChangedError
	require.ErrorAs(t, err, &changed)
	assert.Equal(t, []string{"tools/.gitignore"}, changed.Files)
	assert.Equal(t, "echo evil\n", f.read(t, "tools/run.sh"))
	assert.Equal(t, "package a // шаг\n", f.read(t, "a.go"))
}

func TestAbortRefusesMovedRepository(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"a.go": "package a // шаг\n"})
	moved := filepath.Join(vcstest.TempDir(t), "moved")
	require.NoError(t, os.Rename(f.main, moved))
	ws, err := gate.Open(t.Context(), moved)
	require.NoError(t, err)

	_, err = ws.Abort(t.Context(), "demo", "1")

	require.ErrorIs(t, err, gate.ErrUnlinkedDir)
	data, err := os.ReadFile(filepath.Join(ws.Scope().StatePath(), "wt", "demo", "a.go"))
	require.NoError(t, err)
	assert.Equal(t, "package a // шаг\n", string(data))
	view, err := ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StateRunning, view.Attempt.State)
}

func TestAbortAfterInterruptedFinish(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"a.go": "package a // шаг\n", "b.go": "package a\n"})
	unlock := lockStepDir(t, f)
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.Error(t, err)
	unlock()
	f.write(t, map[string]string{"c.go": "package a\n"})

	view, err := f.ws.Abort(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Equal(t, gate.StateAborted, view.Attempt.State)
	assert.Len(t, view.Files, 3, "post снят заново, а не взят от прерванного finish")
	assert.Equal(t, "package a\n", f.read(t, "a.go"))
	assert.NoFileExists(t, filepath.Join(f.wt, "b.go"))
	assert.NoFileExists(t, filepath.Join(f.wt, "c.go"))
}

func TestNewGateIgnoresLeftoverPost(t *testing.T) {
	f := newPending(t)
	require.NoError(t, os.RemoveAll(filepath.Join(f.state, "gates", "demo")))

	_, err := f.ws.Start(t.Context(), "demo", "1")

	require.NoError(t, err)
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Empty(t, view.Attempt.Post)
	assert.Empty(t, view.Files)
}

func TestCommentAfterInterruptedAccept(t *testing.T) {
	f := newPending(t)
	unlock := lockStepDir(t, f)
	_, err := f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка повтора")
	require.Error(t, err)
	unlock()

	_, err = f.ws.Comment(t.Context(), "demo", "1", "a.go", 1, "проверить")

	require.ErrorIs(t, err, gate.ErrAcceptUnfinished)
	view, err := f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка повтора")
	require.NoError(t, err)
	assert.Equal(t, gate.StateAccepted, view.Attempt.State)
	report := f.read(t, "openspec/changes/demo/report.md")
	assert.Equal(t, 1, strings.Count(report, "попытка 1\n"))
}

func TestOpenRefusesForeignProjectRootInManagedWorktree(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"sub/openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [x] 1.1 задача\n"})

	_, err := gate.Open(t.Context(), filepath.Join(f.wt, "sub"))

	require.ErrorIs(t, err, gate.ErrProjectScope)
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, gate.StateRunning, view.Attempt.State)
}

func TestDecisionRefusesStaleFinish(t *testing.T) {
	f := newPending(t)
	f.write(t, map[string]string{"a.go": "package a // ещё правка\n"})
	unlock := lockStepDir(t, f)
	_, err := f.ws.Finish(t.Context(), "demo", "1")
	require.Error(t, err)
	unlock()

	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")

	require.ErrorIs(t, err, gate.ErrStaleFinish)
	_, err = f.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	view, err := f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка повтора finish")
	require.NoError(t, err)
	assert.Equal(t, gate.StateAccepted, view.Attempt.State)
}

func TestAbortRepeatsAfterFailedRollback(t *testing.T) {
	f := newRunning(t)
	f.write(t, map[string]string{"a.go": "package a // шаг\n", "locked/b.go": "package b\n"})
	locked := filepath.Join(f.wt, "locked")
	require.NoError(t, os.Chmod(locked, 0o555))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	_, err := f.ws.Abort(t.Context(), "demo", "1")
	require.Error(t, err)
	post := vcstest.Git(t, f.main, "rev-parse", f.snapshotRef("demo/1/1/post"))
	require.NoError(t, os.Chmod(locked, 0o755))

	view, err := f.ws.Abort(t.Context(), "demo", "1")

	require.NoError(t, err)
	assert.Equal(t, gate.StateAborted, view.Attempt.State)
	assert.Equal(t, post, view.Attempt.Post, "повтор берёт уже снятый post")
	assert.Equal(t, "package a\n", f.read(t, "a.go"))
	assert.NoDirExists(t, locked)
}
