package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

type readiness struct {
	Ready  json.RawMessage `json:"ready"`
	Reason string          `json:"readyReason"`
}

func TestCheckCancellationPreservesRun(t *testing.T) {
	root := checkedProject(t, readyTasks, false)
	vcstest.Write(t, root, map[string]string{"sdd.yaml": "checks:\n  full:\n    - { name: test, run: 'sleep 30' }\n"})
	saveFull(t, root, checks.StatePassed)
	repo, err := vcs.Open(t.Context(), root)
	require.NoError(t, err)
	tree, err := repo.Tree(t.Context())
	require.NoError(t, err)
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	cmd := NewRoot("test")
	cmd.SetArgs([]string{"check", "full", "--root", root})
	err = cmd.ExecuteContext(ctx)
	require.Error(t, err)
	state, err := ws.Outcome(tree, checks.LevelFull)
	require.NoError(t, err)
	assert.Equal(t, checks.StatePassed, state)
}

func statusOf(t *testing.T, root string) readiness {
	t.Helper()
	stdout, code := run(t, root, "status", "demo", "--json")
	require.Equal(t, CodeOK, code, stdout)
	var doc struct {
		Changes []readiness `json:"changes"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	require.Len(t, doc.Changes, 1)
	return doc.Changes[0]
}

// checkedProject commits the demo change and, if config is true, configures full checks in sdd.yaml.
func checkedProject(t *testing.T, tasks string, config bool) string {
	t.Helper()
	files := map[string]string{
		"openspec/changes/demo/tasks.md":    tasks,
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"a.go":                              "package a\n",
	}
	if config {
		files["sdd.yaml"] = "checks:\n  full:\n    - { name: test, run: \"true\" }\n"
	}
	return vcstest.Init(t, files)
}

// saveFull saves a full check run for the current tree at root. For an invalid
// run, the post-run tree differs from the current tree.
func saveFull(t *testing.T, root string, state checks.State) {
	t.Helper()
	repo, err := vcs.Open(t.Context(), root)
	require.NoError(t, err)
	tree, err := repo.Tree(t.Context())
	require.NoError(t, err)
	after := tree
	if state == checks.StateInvalid {
		after = strings.Repeat("a", len(tree))
	}
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	now := time.Now().UTC()
	result := checks.Result{Name: "test", Run: "true", State: checks.StatePassed, Exited: true}
	if state == checks.StateFailed {
		result.State = checks.StateFailed
		result.Exit = 1
	}
	record := checks.Run{Level: checks.LevelFull, Tree: tree, TreeAfter: after, State: state,
		Started: now, Finished: now, Checks: []checks.Result{result}}
	require.NoError(t, ws.SaveRun(record))
}

func TestStatusReadinessWithChecks(t *testing.T) {
	cases := []struct {
		name   string
		tasks  string
		config bool
		saved  checks.State
		edit   bool
		ready  string
		reason string
	}{
		{name: "проверки не настроены", tasks: readyTasks, ready: "null", reason: "checks-missing"},
		{name: "нет прогона на дереве", tasks: readyTasks, config: true, ready: "null", reason: "checks-stale"},
		{name: "зелёный full", tasks: readyTasks, config: true, saved: checks.StatePassed, ready: "true"},
		{
			name: "правка после прогона", tasks: readyTasks, config: true, saved: checks.StatePassed, edit: true,
			ready: "null", reason: "checks-stale",
		},
		{
			name: "красный full", tasks: readyTasks, config: true, saved: checks.StateFailed,
			ready: "false", reason: "checks-failed",
		},
		{
			name: "прогон поменял дерево", tasks: readyTasks, config: true, saved: checks.StateInvalid,
			ready: "null", reason: "checks-invalid",
		},
		{name: "открытая работа важнее проверок", tasks: openTasks, ready: "false", reason: "open-work"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := checkedProject(t, tc.tasks, tc.config)
			if tc.saved != "" {
				saveFull(t, root, tc.saved)
			}
			if tc.edit {
				vcstest.Write(t, root, map[string]string{"a.go": "package a // правка\n"})
			}

			got := statusOf(t, root)

			assert.JSONEq(t, tc.ready, string(got.Ready))
			assert.Equal(t, tc.reason, got.Reason)
		})
	}
}

func TestStatusTreeUnknown(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{
			name: "вне git-репозитория",
			setup: func(t *testing.T) string {
				vcstest.Isolate(t)
				root := fixture(t, map[string]string{"demo": readyTasks})
				config := "checks:\n  full:\n    - { name: test, run: \"true\" }\n"
				vcstest.Write(t, root, map[string]string{"sdd.yaml": config})
				return root
			},
		},
		{
			name: "git нет в PATH",
			setup: func(t *testing.T) string {
				root := checkedProject(t, readyTasks, true)
				t.Setenv("PATH", t.TempDir())
				return root
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.setup(t)

			got := statusOf(t, root)

			assert.JSONEq(t, "null", string(got.Ready))
			assert.Equal(t, "tree-unknown", got.Reason)
		})
	}
}

func TestStatusWithOpenWorkNeedsNoGit(t *testing.T) {
	root := checkedProject(t, openTasks, true)
	t.Setenv("PATH", t.TempDir())

	got := statusOf(t, root)

	assert.JSONEq(t, "false", string(got.Ready))
	assert.Equal(t, "open-work", got.Reason)
}

func TestStatusRunInOtherWorkingCopy(t *testing.T) {
	main := checkedProject(t, readyTasks, true)
	wt := filepath.Join(vcstest.TempDir(t), "demo")
	vcstest.Git(t, main, "worktree", "add", "--quiet", "-b", "change/demo", wt)
	vcstest.Write(t, wt, map[string]string{"b.go": "package a\n"})
	saveFull(t, wt, checks.StatePassed)

	inWorktree := statusOf(t, wt)
	inMain := statusOf(t, main)

	assert.JSONEq(t, "true", string(inWorktree.Ready))
	assert.JSONEq(t, "null", string(inMain.Ready))
	assert.Equal(t, "checks-stale", inMain.Reason)
}

func TestStatusCorruptConfig(t *testing.T) {
	root := checkedProject(t, readyTasks, false)
	vcstest.Write(t, root, map[string]string{"sdd.yaml": "chekcs:\n  full: []\n"})

	_, code, err := exec(t, "status", "--root", root)

	assert.Equal(t, CodeReadError, code)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sdd.yaml")
	assert.Contains(t, err.Error(), "chekcs")
}

func TestCheckCommand(t *testing.T) {
	cases := []struct {
		name    string
		command string
		state   string
		code    int
	}{
		{name: "успех", command: "true", state: "passed", code: CodeOK},
		{name: "ошибка", command: "echo failed; exit 2", state: "failed", code: CodeChecks},
		{name: "изменение дерева", command: "touch changed", state: "invalid", code: CodeChecks},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := checkedProject(t, readyTasks, false)
			config := "checks:\n  fast:\n    - name: test\n      run: '" + tc.command + "'\n"
			vcstest.Write(t, root, map[string]string{"sdd.yaml": config})
			out, code := run(t, root, "check", "fast", "--json")
			require.Equal(t, tc.code, code, out)
			var doc struct {
				Schema int    `json:"schema"`
				State  string `json:"state"`
				Checks []struct {
					Exit *int   `json:"exit"`
					Tail string `json:"tail"`
				} `json:"checks"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &doc))
			assert.Equal(t, 1, doc.Schema)
			assert.Equal(t, tc.state, doc.State)
			require.Len(t, doc.Checks, 1)
			require.NotNil(t, doc.Checks[0].Exit)
			if tc.state == "failed" {
				assert.Equal(t, 2, *doc.Checks[0].Exit)
				assert.Contains(t, doc.Checks[0].Tail, "failed")
			}
		})
	}
}

func TestCheckPreconditions(t *testing.T) {
	t.Run("набор не настроен", func(t *testing.T) {
		root := checkedProject(t, readyTasks, false)
		_, code, err := exec(t, "check", "full", "--root", root)
		assert.Equal(t, CodePreflight, code)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "checks.full")
		assert.Contains(t, err.Error(), "sdd.yaml")
	})
	t.Run("git отсутствует", func(t *testing.T) {
		root := checkedProject(t, readyTasks, true)
		t.Setenv("PATH", t.TempDir())
		_, code, err := exec(t, "check", "full", "--root", root)
		assert.Equal(t, CodePreflight, code)
		require.Error(t, err)
	})
	t.Run("вне репозитория", func(t *testing.T) {
		vcstest.Isolate(t)
		root := fixture(t, map[string]string{"demo": readyTasks})
		vcstest.Write(t, root, map[string]string{"sdd.yaml": "checks:\n  full:\n    - { name: test, run: 'true' }\n"})
		_, code, err := exec(t, "check", "full", "--root", root)
		assert.Equal(t, CodePreflight, code)
		require.Error(t, err)
	})
	t.Run("неизвестный набор", func(t *testing.T) {
		root := checkedProject(t, readyTasks, true)
		out, code, err := exec(t, "check", "slow", "--root", root)
		assert.Equal(t, CodeUsage, code)
		require.Error(t, err)
		assert.Contains(t, out, "check <fast|full>")
	})
}
