package guard_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/guard"
)

func TestGuardPreservesRepeatReviewTask(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := "openspec/changes/demo/tasks.md"
	file := filepath.Join(dir, filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
	tasks := "## Acceptance fixes\n- [ ] F1 Исправить\n- [ ] F2 Re-run review on fixes <!-- SDD -->\n"
	require.NoError(t, os.WriteFile(file, []byte(tasks), 0o600))
	for _, test := range []struct {
		item string
		want guard.Decision
	}{
		{"F1", guard.Allow},
		{"F2", guard.Deny},
	} {
		t.Run(test.item, func(t *testing.T) {
			input, err := json.Marshal(
				map[string]string{"path": path, "old": "[ ] " + test.item, "new": "[x] " + test.item},
			)
			require.NoError(t, err)
			event := guard.Event{Schema: guard.Schema, Tool: guard.ToolEdit, CWD: dir, Input: input}
			data, err := json.Marshal(event)
			require.NoError(t, err)
			scope := guard.Context{Worktree: dir, Change: "demo", Section: "fixes", RepeatReview: true}
			decision, err := guard.Check(scope, bytes.NewReader(data))
			require.NoError(t, err)
			assert.Equal(t, test.want, decision.Decision)
		})
	}
}
