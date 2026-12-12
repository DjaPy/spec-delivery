package gate_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestScopedWorktreeRejectsSiblingProjectCWD(t *testing.T) {
	const (
		project = "projects/messages"
		sibling = "projects/feed"
		name    = "search"
	)
	files := make(map[string]string)
	for _, dir := range []string{project, sibling} {
		files[dir+"/openspec/changes/search/tasks.md"] = "## 1. Работа\n- [ ] Сделать\n\n## Review\n- [ ] Проверить\n"
		files[dir+"/openspec/changes/search/proposal.md"] = "## Mode\n\ninteractive\n"
		files[dir+"/sdd.yaml"] = "checks:\n  fast:\n    - name: smoke\n      run: 'true'\n"
	}
	main := vcstest.Init(t, files)
	ws, err := gate.Open(t.Context(), filepath.Join(main, project))
	require.NoError(t, err)
	base := vcstest.Git(t, main, "rev-parse", "HEAD")
	key := strings.Repeat("a", 64)
	chain, err := ws.ChainWorktree(t.Context(), key, base)
	require.NoError(t, err)
	state := ws.Scope().StatePath()
	wt := filepath.Join(state, "wt", name)
	branch := ws.ChainRepository().ChangeBranch(name)
	vcstest.Git(t, main, "worktree", "add", "--quiet", "-b", branch, wt)
	for _, checkout := range []string{wt, chain.Repo.Dir()} {
		wanted := filepath.Join(checkout, project)
		peer := filepath.Join(checkout, sibling)
		require.DirExists(t, wanted)
		require.DirExists(t, peer)
		backup := filepath.Join(checkout, "original-project")
		require.NoDirExists(t, backup)
		require.NoError(t, os.Rename(wanted, backup))
		require.NoError(t, os.Symlink(peer, wanted))
	}

	_, err = ws.Start(t.Context(), name, "1")
	require.ErrorIs(t, err, gate.ErrProjectScope)
	err = ws.WithExecution(t.Context(), name, func(owner gate.Execution) error {
		_, prepareErr := owner.Prepare(t.Context(), "1", func(context.Context, gate.Prepared) error {
			t.Error("проверка исполнителя не должна получать документы соседнего проекта")
			return nil
		})
		require.ErrorIs(t, prepareErr, gate.ErrProjectScope)
		_, projectErr := owner.FinalProject(t.Context())
		require.ErrorIs(t, projectErr, gate.ErrProjectScope)
		return nil
	})
	require.NoError(t, err)
	_, err = ws.ChainWorktree(t.Context(), key, base)
	require.ErrorIs(t, err, gate.ErrProjectScope)

	views, err := ws.List(t.Context(), []string{name})
	require.NoError(t, err)
	require.Empty(t, views)
	prefix := "refs/sdd-v2/projects/" + ws.Scope().Key
	require.Empty(t, vcstest.Git(t, main, "for-each-ref", prefix))
}

func TestPrepareBeforeWorktree(t *testing.T) {
	validTasks := "## 1. Работа\n- [ ] Сделать\n\n## Review\n- [ ] Проверить\n"
	fast := "checks:\n  fast:\n    - name: smoke\n      run: 'true'\n"
	unavailable := errors.New("исполняемый файл не найден")
	for _, tt := range []struct {
		name, step, tasks, config string
		agentErr                  error
		want                      any
		wantAgentCheck            bool
	}{
		{name: "неизвестный раздел", step: "2", tasks: validTasks, config: fast, want: new(gate.NotFoundError)},
		{name: "форма поломана", step: "1", tasks: validTasks + "\n## Чужой\n- [ ] Задача\n",
			config: fast, want: new(gate.ArtifactError)},
		{name: "без быстрых проверок", step: "1", tasks: validTasks, want: new(gate.PreflightError)},
		{name: "без исполнителя", step: "1", tasks: validTasks, config: fast, agentErr: unavailable,
			want: new(gate.AgentUnavailable), wantAgentCheck: true},
		{name: "готовность из коммита", step: "1", tasks: validTasks, config: fast, wantAgentCheck: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{
				"openspec/changes/demo/tasks.md":    tt.tasks,
				"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
			}
			if tt.config != "" {
				files["sdd.yaml"] = tt.config
			}
			dir := vcstest.Init(t, files)
			if tt.want == nil {
				vcstest.Write(t, dir, map[string]string{
					"openspec/changes/demo/tasks.md": "неподготовленные правки\n",
					"sdd.yaml":                       "сломанная настройка\n",
				})
			}
			ctx := t.Context()
			ws, err := gate.Open(ctx, dir)
			require.NoError(t, err)
			called := false
			err = ws.WithExecution(ctx, "demo", func(owner gate.Execution) error {
				input, prepareErr := owner.Prepare(ctx, tt.step, func(context.Context, gate.Prepared) error {
					called = true
					return tt.agentErr
				})
				if prepareErr != nil {
					return fmt.Errorf("проверить условия: %w", prepareErr)
				}
				assert.Equal(t, validTasks, string(input.Tasks))
				assert.Len(t, input.Config.Fast, 1)
				return nil
			})
			if tt.want == nil {
				require.NoError(t, err)
			} else {
				require.ErrorAs(t, err, tt.want)
			}
			assert.Equal(t, tt.wantAgentCheck, called)
			assert.NoDirExists(t, filepath.Join(ws.Scope().StatePath(), "wt", "demo"))
			branch := "sdd-v2/change/" + ws.Scope().Key + "/demo"
			assert.Empty(t, vcstest.Git(t, dir, "branch", "--list", branch))
		})
	}
}
