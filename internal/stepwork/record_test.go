package stepwork_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/stepwork"
)

func TestExecutionRecordDuringLaunch(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "чтение"
		if fail {
			name = "ошибка следующей записи"
		}
		t.Run(name, func(t *testing.T) {
			ws := fixture(t)
			agent := scenario(t, []string{"готово"}, false, false)
			ctx := t.Context()
			seen := ""
			agent.observe = func(req agents.Request) {
				seen = filepath.Base(req.RuntimeDir)
				require.Equal(t, filepath.Join(ws.Root(), ".sdd", "runs", seen), req.RuntimeDir)
				require.FileExists(t, req.ContextFile)
				record, err := ws.ReadExecution(seen)
				require.NoError(t, err)
				require.Equal(t, gate.PhaseAgent, record.Phase)
				assert.Equal(t, gate.RunRunning, record.State)
				assert.Equal(t, 1, record.Attempt)
				assert.NotEmpty(t, record.Pre)
				if fail {
					file := req.RuntimeDir + ".yaml"
					require.NoError(t, os.Rename(file, file+".bak"))
					require.NoError(t, os.Mkdir(file, 0o700))
				}
			}
			req := stepwork.Request{
				Change:   "demo",
				Step:     "1",
				Agent:    agents.Pi,
				Executor: agent,
				Timeout:  10 * time.Second,
			}
			result, err := stepwork.Execute(ctx, ws, req)
			require.NotEmpty(t, seen)
			if fail {
				require.ErrorAs(t, err, new(stepwork.RecordWriteError))
				assert.Equal(t, gate.StateRunning, result.View.Attempt.State)
				assert.Equal(t, "готово", readOutput(t, result.View.Worktree))
				assert.Empty(t, result.Fast.Tree)
				return
			}
			require.NoError(t, err)
			require.Equal(t, seen, result.Record.ID)
			require.FileExists(t, filepath.Join(ws.Root(), ".sdd", "runs", "checks", result.Fast.Tree, "fast.yaml"))
			bad := gate.NewRunRecord("demo", "1", string(agents.Pi), "")
			file := filepath.Join(ws.Root(), ".sdd", "runs", bad.ID+".yaml")
			data, readErr := os.ReadFile(filepath.Join(ws.Root(), ".sdd", "runs", seen+".yaml"))
			require.NoError(t, readErr)
			require.NoError(t, os.WriteFile(file, data, 0o600))
			_, err = ws.ReadExecution(bad.ID)
			require.ErrorAs(t, err, new(project.ReadError))
		})
	}
}
