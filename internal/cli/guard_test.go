package cli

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

func TestGuardCommand(t *testing.T) {
	root, wt := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "context.json")
	for _, tt := range []struct {
		name  string
		flags []string
		mode  guard.Mode
		input string
		code  int
		want  guard.Decision
	}{
		{"приёмка", []string{"--interactive"}, guard.Interactive, "git commit -m test", CodeOK, guard.Deny},
		{"самостоятельно", []string{"--run"}, guard.Run, "git commit -m test", CodeOK, guard.Allow},
		{"неопределённость", []string{"--run"}, guard.Run, "unknown-tool", CodeOK, guard.Ask},
		{"оба режима", []string{"--interactive", "--run"}, guard.Run, "", CodeUsage, ""},
		{"режим не совпадает", []string{"--run"}, guard.Interactive, "", CodeReadError, ""},
		{"испорченный JSON", []string{"--interactive"}, guard.Interactive, "", CodeReadError, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal(guard.Context{
				Schema: guard.Schema, Root: root, Worktree: wt, Change: "example", Section: "1",
				Attempt: 1, Mode: tt.mode, AllowCommit: tt.mode == guard.Run,
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, data, 0o600))
			input := "{"
			if tt.input != "" {
				payload, marshalErr := json.Marshal(map[string]string{"command": tt.input})
				require.NoError(t, marshalErr)
				event, eventErr := json.Marshal(guard.Event{
					Schema: guard.Schema, Tool: guard.ToolShell, CWD: wt, Input: payload,
				})
				require.NoError(t, eventErr)
				input = string(event)
			}
			cmd := NewRoot("test")
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetIn(strings.NewReader(input))
			cmd.SetArgs(append([]string{"guard", "--context", file}, tt.flags...))
			assert.Equal(t, tt.code, codeOf(cmd.Execute()))
			if tt.code != CodeOK {
				assert.Empty(t, out.String())
				return
			}
			var result guard.Result
			require.NoError(t, json.Unmarshal(out.Bytes(), &result))
			assert.Equal(t, guard.Schema, result.Schema)
			assert.Equal(t, tt.want, result.Decision)
		})
	}
}
