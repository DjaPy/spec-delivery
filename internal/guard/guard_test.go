package guard_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/guard"
)

func TestDecisions(t *testing.T) {
	wt := t.TempDir()
	taskPath := "openspec/changes/example/tasks.md"
	tasks := filepath.Join(wt, taskPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(tasks), 0o755))
	require.NoError(t, os.WriteFile(tasks, []byte("## 1. Работа\n- [ ] Своя\n## Acceptance\n- [ ] Чужая\n"), 0o600))
	for _, tt := range []struct {
		name, tool, input string
		run               bool
		want              guard.Decision
	}{
		{"вторая команда", "shell", `{"command":"git status && git commit -m test"}`, false, guard.Deny},
		{"окружение и путь", "shell", `{"command":"env GIT_DIR=.git git -C . commit -m test"}`, false, guard.Deny},
		{"подстановка", "shell", `{"command":"$(command -v git) status"}`, false, guard.Ask},
		{"чтение", "shell", `{"command":"rg 'git commit' docs/"}`, false, guard.Allow},
		{"запись результата", "shell", `{"command":"git commit -m test"}`, true, guard.Allow},
		{"настройки", "shell", `{"command":"echo test > sdd.yaml"}`, false, guard.Deny},
		{"смена каталога", "shell", `{"command":"cd openspec && echo test > ../sdd.yaml"}`, false, guard.Ask},
		{"своя отметка", "edit", `{"old":"[ ] Своя","new":"[x] Своя"}`, false, guard.Allow},
		{"отметка человека", "edit", `{"old":"[ ] Чужая","new":"[x] Чужая"}`, false, guard.Deny},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := guard.Context{Worktree: wt, Change: "example", Section: "1", Mode: guard.Interactive}
			if tt.run {
				c.Mode, c.AllowCommit = guard.Run, true
			}
			input := strings.Replace(tt.input, "{", `{"path":"`+taskPath+`",`, 1)
			if tt.tool == "shell" {
				input = tt.input
			}
			e := guard.Event{Schema: guard.Schema, Tool: tt.tool, CWD: wt, Input: json.RawMessage(input)}
			data, err := json.Marshal(e)
			require.NoError(t, err)
			dir, err := filepath.EvalSymlinks(wt)
			require.NoError(t, err)
			c.Worktree = dir
			result, err := guard.Check(c, bytes.NewReader(data))
			require.NoError(t, err)
			assert.Equal(t, tt.want, result.Decision)
		})
	}
}

func TestInvalidInputs(t *testing.T) {
	for _, input := range []string{`{`, `{"schema":2,"tool":"other","cwd":"/","input":{}}`, `null`} {
		t.Run(input, func(t *testing.T) {
			_, err := guard.Check(guard.Context{}, strings.NewReader(input))
			require.Error(t, err)
		})
	}
	_, err := guard.LoadContext(strings.NewReader(`{"schema":1,"mode":"run"}`), guard.Interactive)
	require.ErrorContains(t, err, "режим не совпадает")
}
