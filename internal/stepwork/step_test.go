package stepwork_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/agents/fake"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/stepwork"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestStepExecution(t *testing.T) {
	for _, tt := range []struct {
		name       string
		writes     []string
		fast       checks.State
		agentError bool
		limits     bool
	}{
		{name: "сразу приёмка", writes: []string{"готово"}, fast: checks.StatePassed},
		{name: "исправление помогло", writes: []string{"ошибка", "готово"}, fast: checks.StatePassed},
		{name: "исправление не помогло", writes: []string{"ошибка", "всё ещё ошибка"}, fast: checks.StateFailed},
		{name: "ошибка после правки", writes: []string{"ошибка"}, agentError: true},
		{name: "время истекло после правки", writes: []string{"ошибка"}, limits: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws := fixture(t)
			agent := scenario(t, tt.writes, tt.agentError, tt.limits)
			req := stepwork.Request{
				Change:   "demo",
				Step:     "1",
				Agent:    agents.Pi,
				Executor: agent,
				Timeout:  10 * time.Second,
			}
			if tt.limits {
				req.Timeout = 500 * time.Millisecond
			}
			ctx := t.Context()
			got, err := stepwork.Execute(ctx, ws, req)
			assertOutcome(t, err, tt.agentError, tt.limits)
			require.Equal(t, gate.StatePending, got.View.Attempt.State)
			require.Len(t, agent.prompts, len(tt.writes))
			assert.Equal(t, len(tt.writes)-1, got.Fixes)
			assert.Equal(t, tt.fast, got.FastState)
			saved, readErr := ws.ReadExecution(got.Record.ID)
			require.NoError(t, readErr)
			assert.Equal(t, gate.PhaseDone, saved.Phase)
			assert.True(t, saved.Pending)
			assert.Equal(t, got.View.Attempt.Post, saved.Post)
			assertSavedOutcome(t, saved.State, tt.agentError, tt.limits)
			assertTree(t, ws, got)
			if got.Fixes > 0 {
				assert.Contains(t, agent.prompts[1], "Однократное исправление")
				assert.Contains(t, agent.prompts[1], "не получилось")
			}
			assert.Equal(t, "исходник", readOutput(t, ws.Root()))
			assert.Equal(t, tt.writes[len(tt.writes)-1], readOutput(t, got.View.Worktree))
		})
	}
}

func TestStepWithoutWorkStaysOpen(t *testing.T) {
	for _, steps := range [][]string{nil, {"только отметки"}} {
		t.Run(fmt.Sprint(steps), func(t *testing.T) {
			ws := fixture(t)
			agent := scenario(t, steps, false, false)
			ctx := t.Context()
			req := stepwork.Request{
				Change:   "demo",
				Step:     "1",
				Agent:    agents.Pi,
				Executor: agent,
				Timeout:  10 * time.Second,
			}
			got, err := stepwork.Execute(ctx, ws, req)
			require.ErrorAs(t, err, new(stepwork.Failed))
			assert.Equal(t, gate.StateRunning, got.View.Attempt.State)
			kept := readTasks(t, got.View.Worktree)
			assert.Equal(t, len(steps) > 0, strings.Contains(kept, "[x] Сделать"))
			if len(steps) > 0 {
				vcstest.Write(t, got.View.Worktree, map[string]string{"output.txt": "ручная работа"})
				finished, finishErr := ws.Finish(ctx, req.Change, req.Step)
				require.NoError(t, finishErr)
				require.Equal(t, gate.StatePending, finished.Attempt.State)
				return
			}
			aborted, err := ws.Abort(ctx, req.Change, req.Step)
			require.NoError(t, err)
			assert.Equal(t, gate.StateAborted, aborted.Attempt.State)
		})
	}
}

func TestChangingChecksDoNotVerifyFinalSnapshot(t *testing.T) {
	ws := fixtureWithCheck(t, "printf x >> checked.txt")
	agent := scenario(t, []string{"готово", "исправлено"}, false, false)
	ctx := t.Context()
	req := stepwork.Request{Change: "demo", Step: "1", Agent: agents.Pi, Executor: agent, Timeout: 10 * time.Second}
	got, err := stepwork.Execute(ctx, ws, req)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Fixes)
	assert.Equal(t, gate.StatePending, got.View.Attempt.State)
	assert.Equal(t, checks.StateInvalid, got.FastState)
	assert.Equal(t, checks.StateUnchecked, got.View.Checks.Fast)
	require.NotEqual(t, got.Fast.Tree, got.Fast.TreeAfter)
	assert.Contains(t, agent.prompts[1], "invalid")
	_, err = ws.Decide(ctx, req.Change, req.Step, gate.StateRefined, gate.RefineCode)
	require.NoError(t, err)
	next := scenario(t, []string{"доработано", "новое исправление"}, false, false)
	req.Executor = next
	_, err = stepwork.Apply(ctx, ws, req)
	require.NoError(t, err)
	require.NotEmpty(t, next.prompts)
	assert.Contains(t, next.prompts[0], "Прежние проверки, исход invalid")
}

func assertSavedOutcome(t *testing.T, state gate.RunState, fail, expired bool) {
	t.Helper()
	want := gate.RunPending
	switch {
	case fail:
		want = gate.RunFailed
	case expired:
		want = gate.RunInterrupted
	}
	assert.Equal(t, want, state)
}

func assertOutcome(t *testing.T, err error, fail, expired bool) {
	t.Helper()
	switch {
	case fail:
		require.ErrorAs(t, err, new(stepwork.Failed))
	case expired:
		require.ErrorAs(t, err, new(stepwork.Interrupted))
	default:
		require.NoError(t, err)
	}
}

func assertTree(t *testing.T, ws gate.Workspace, got stepwork.Result) {
	t.Helper()
	if got.Fast.Tree == "" {
		return
	}
	ctx := t.Context()
	repo, err := vcs.Open(ctx, ws.Root())
	require.NoError(t, err)
	tree, err := repo.CommitTree(ctx, got.View.Attempt.Post)
	require.NoError(t, err)
	require.Equal(t, got.Fast.Tree, tree)
	recorded, err := ws.Outcome(tree, checks.LevelFast)
	require.NoError(t, err)
	assert.Equal(t, got.FastState, recorded)
	assert.Equal(t, got.FastState, got.View.Checks.Fast)
}

func fixture(t *testing.T) gate.Workspace {
	t.Helper()
	ws := fixtureWithCheck(
		t,
		"case $(cat output.txt) in готово|исходник) exit 0;; *) echo не получилось; exit 1;; esac",
	)
	return ws
}

func fixtureWithCheck(t *testing.T, command string) gate.Workspace {
	t.Helper()
	files := map[string]string{
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"openspec/changes/demo/tasks.md":    "## 1. Работа\n- [ ] Сделать\n\n## Review\n- [ ] Проверить\n",
		"output.txt":                        "исходник",
		"sdd.yaml":                          "checks:\n  fast:\n    - name: smoke\n      run: '" + command + "'\n",
	}
	root := vcstest.Init(t, files)
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	return ws
}

func readOutput(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "output.txt"))
	require.NoError(t, err)
	return string(data)
}

func readTasks(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "openspec", "changes", "demo", "tasks.md"))
	require.NoError(t, err)
	return string(data)
}

type ordered struct {
	bin     string
	files   []string
	prompts []string
	observe func(agents.Request)
}

func (a *ordered) Preflight(ctx context.Context) error {
	f := fake.Executor{Path: a.bin}
	if err := f.Preflight(ctx); err != nil {
		return fmt.Errorf("проверить заменитель: %w", err)
	}
	return nil
}

func (a *ordered) Launch(ctx context.Context, req agents.Request) (agents.Result, error) {
	i := len(a.prompts)
	a.prompts = append(a.prompts, req.Prompt)
	if a.observe != nil {
		a.observe(req)
	}
	if i >= len(a.files) {
		return agents.Result{}, fmt.Errorf("лишнее обращение к исполнителю")
	}
	f := fake.Executor{Path: a.bin, Scenario: a.files[i]}
	got, err := f.Launch(ctx, req)
	if err != nil {
		return got, fmt.Errorf("запустить заменитель: %w", err)
	}
	return got, nil
}

func scenario(t *testing.T, writes []string, fail, expire bool) *ordered {
	t.Helper()
	bin, err := filepath.Abs("../../bin/sdd-fake-agent")
	require.NoError(t, err)
	a := &ordered{bin: bin}
	dir := t.TempDir()
	if len(writes) == 0 {
		writes = []string{""}
	}
	for i, output := range writes {
		s := fake.Scenario{Writes: map[string]string{}}
		switch output {
		case "":
		case "только отметки":
			s.Writes["openspec/changes/demo/tasks.md"] = "## 1. Работа\n- [x] Сделать\n\n## Review\n- [ ] Проверить\n"
		default:
			s.Writes["output.txt"] = output
		}
		if fail {
			s.Exit = 7
		}
		if expire {
			s.WaitMS = 10_000
		}
		data, marshalErr := json.Marshal(s)
		require.NoError(t, marshalErr)
		file := filepath.Join(dir, strconv.Itoa(i)+".json")
		require.NoError(t, os.WriteFile(file, data, 0o600))
		a.files = append(a.files, file)
	}
	return a
}
