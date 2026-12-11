package fake_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/agents/fake"
	"github.com/djapy/spec-delivery/internal/execgroup"
)

func TestScenario(t *testing.T) {
	tests := []struct {
		name     string
		scenario fake.Scenario
		timeout  time.Duration
		cancel   bool
		want     execgroup.State
	}{
		{name: "запись", scenario: fake.Scenario{Writes: map[string]string{"a.txt": "готово"}}, want: execgroup.Passed},
		{name: "ошибка", scenario: fake.Scenario{Exit: 7, Output: "ошибка"}, want: execgroup.Failed},
		{
			name:     "время",
			scenario: fake.Scenario{WaitMS: 30000},
			timeout:  100 * time.Millisecond,
			want:     execgroup.Timeout,
		},
		{name: "отмена", scenario: fake.Scenario{WaitMS: 30000}, cancel: true, want: execgroup.Interrupted},
		{name: "потомок", scenario: fake.Scenario{ChildMS: 30000, KeepChild: true}, want: execgroup.Passed},
		{name: "хвост", scenario: fake.Scenario{Output: strings.Repeat("строка\n", 10000)}, want: execgroup.Passed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.scenario.ChildMS > 0 {
				tt.scenario.PIDFile = filepath.Join(t.TempDir(), "pid")
			}
			data, err := json.Marshal(tt.scenario)
			require.NoError(t, err)
			file := filepath.Join(t.TempDir(), "scenario.json")
			require.NoError(t, os.WriteFile(file, data, 0o600))
			binary, err := filepath.Abs("../../../bin/sdd-fake-agent")
			require.NoError(t, err)
			executor := fake.Executor{Path: binary, Scenario: file}
			require.NoError(t, executor.Preflight(t.Context()))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancel {
				time.AfterFunc(100*time.Millisecond, cancel)
			}
			timeout := tt.timeout
			if timeout == 0 {
				timeout = time.Minute
			}
			res, err := executor.Launch(ctx, agents.Request{Dir: dir, Prompt: "`не команда` $(тоже)", Timeout: timeout})
			require.NoError(t, err)
			assert.Equal(t, tt.want, res.State)
			assert.LessOrEqual(t, len(res.Tail), 8<<10)
			assert.LessOrEqual(t, len(strings.Split(res.Tail, "\n")), 50)
			for name, content := range tt.scenario.Writes {
				got, readErr := os.ReadFile(filepath.Join(dir, name))
				require.NoError(t, readErr)
				assert.Equal(t, content, string(got))
			}
			if tt.scenario.ChildMS > 0 {
				data, readErr := os.ReadFile(tt.scenario.PIDFile)
				require.NoError(t, readErr)
				pid, parseErr := strconv.Atoi(string(data))
				require.NoError(t, parseErr)
				assert.Eventually(t, func() bool {
					killErr := syscall.Kill(pid, 0)
					return errors.Is(killErr, syscall.ESRCH)
				}, 5*time.Second, 50*time.Millisecond)
			}
		})
	}
}
