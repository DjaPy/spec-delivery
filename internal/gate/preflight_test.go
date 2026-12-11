package gate_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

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
			assert.NoDirExists(t, filepath.Join(dir, ".sdd", "wt", "demo"))
			assert.Empty(t, vcstest.Git(t, dir, "branch", "--list", "change/demo"))
		})
	}
}
