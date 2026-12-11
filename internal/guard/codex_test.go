package guard_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/guard"
)

func TestCodexHook(t *testing.T) {
	wt, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	const tasks = "openspec/changes/example/tasks.md"
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(wt, tasks)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wt, tasks),
		[]byte("## 1. Работа\n- [ ] Своя\n## Acceptance\n- [ ] Чужая\n"), 0o600))
	c := guard.Context{Worktree: wt, Change: "example", Section: "1", Mode: guard.Interactive}
	for _, tt := range []struct{ name, tool, command, deny string }{
		{"допустимое чтение", "Bash", "git status", ""},
		{"запись в историю", "Bash", "git commit -m test", "историю"},
		{"запрос человеку", "Bash", "$(unknown)", "Требуется решение человека"},
		{"добавление", "apply_patch", "*** Begin Patch\n*** Add File: hello.txt\n+Hello\n*** End Patch", ""},
		{"настройки", "apply_patch", "*** Begin Patch\n*** Delete File: sdd.yaml\n*** End Patch", "настроек"},
		{"своя задача", "apply_patch",
			"*** Begin Patch\n*** Update File: " + tasks + "\n@@\n-- [ ] Своя\n+- [x] Своя\n*** End Patch", ""},
		{"человеческая задача", "apply_patch",
			"*** Begin Patch\n*** Update File: " + tasks + "\n@@\n-- [ ] Чужая\n+- [x] Чужая\n*** End Patch", "отметки задач"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := map[string]any{
				"hook_event_name": "PreToolUse", "tool_name": tt.tool,
				"cwd": wt, "tool_input": map[string]string{"command": tt.command},
			}
			wire, marshalErr := json.Marshal(input)
			require.NoError(t, marshalErr)
			reply := guard.CheckCodex(c, bytes.NewReader(wire))
			if tt.deny == "" {
				require.Nil(t, reply.Output)
				return
			}
			require.NotNil(t, reply.Output)
			require.Equal(t, string(guard.Deny), reply.Output.Decision)
			require.Contains(t, reply.Output.Reason, tt.deny)
		})
	}
	reply := guard.CheckCodex(c, strings.NewReader("{"))
	require.NotNil(t, reply.Output)
	require.Equal(t, string(guard.Deny), reply.Output.Decision)
}

func TestWriteThroughHardLinkRequiresDecision(t *testing.T) {
	wt, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	source := filepath.Join(t.TempDir(), "other")
	require.NoError(t, os.WriteFile(source, []byte("сохранить"), 0o600))
	require.NoError(t, os.Link(source, filepath.Join(wt, "alias")))
	c := guard.Context{Worktree: wt, Change: "example", Section: "1", Mode: guard.Interactive}
	wire, err := json.Marshal(guard.Event{
		Schema: guard.Schema, CWD: wt, Tool: guard.ToolWrite,
		Input: json.RawMessage(`{"path":"alias","content":"новое содержимое"}`),
	})
	require.NoError(t, err)
	result, err := guard.Check(c, bytes.NewReader(wire))
	require.NoError(t, err)
	require.Equal(t, guard.Ask, result.Decision)
}
