package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

func TestCodexRequiresTrustedHook(t *testing.T) {
	dir := t.TempDir()
	// The local stub replies one line at a time and uses the same input channel for the prompt.
	const script = `#!/bin/sh
if [ "$1" = "exec" ]; then
  printf '%s\n' "$@" "$SDD_CODEX_RUN" "$SDD_CODEX_CONTEXT"
  /bin/cat
  exit
fi
while IFS= read -r request; do
  case "$request" in
    *'"id":1'*) printf '{"id":1,"result":{}}\n' ;;
    *'"id":2'*)
      if [ -n "$SDD_TEST_HOOK_ROOT" ] && [ "$(pwd -P)" != "$SDD_TEST_HOOK_ROOT" ]; then
        printf '{"id":2,"result":{"data":[]}}\n'
      else
        printf '%s\n' "$SDD_TEST_HOOK_REPLY"
      fi
      exit ;;
  esac
done
`
	path := filepath.Join(dir, "codex")
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tt := range []struct {
		name   string
		status string
		on     bool
		flat   bool
		why    string
	}{
		{name: "не подтверждён", status: "untrusted", on: true, flat: true, why: "не подтверждён"},
		{name: "выключен", status: "trusted", flat: true, why: "выключен"},
		{name: "формат 0.171", status: "trusted", on: true, flat: true},
		{name: "вложенные поля", status: "trusted", on: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hook := codexHook{Enabled: tt.on, TrustStatus: tt.status, Event: "preToolUse"}
			if tt.flat {
				hook.HandlerType, hook.Command = "command", CodexHookCommand
			} else {
				hook.Handler.Type, hook.Handler.Command = "command", CodexHookCommand
			}
			reply := map[string]any{"id": 2, "result": map[string]any{
				"data": []map[string][]codexHook{{"hooks": {hook}}},
			}}
			line, err := json.Marshal(reply)
			require.NoError(t, err)
			t.Setenv("SDD_TEST_HOOK_REPLY", string(line))
			c := CodexExecutor{SDD: filepath.Join(dir, "sdd"), Root: dir}
			err = c.Preflight(t.Context())
			if tt.why != "" {
				require.ErrorContains(t, err, tt.why)
				return
			}
			require.NoError(t, err)
			require.NoError(t, c.PreflightReview(t.Context()))
			project, err := filepath.EvalSymlinks(dir)
			require.NoError(t, err)
			t.Setenv("SDD_TEST_HOOK_ROOT", project)
			require.NoError(t, c.Preflight(t.Context()))
			require.Error(t, c.PreflightReview(t.Context()))
			t.Setenv("SDD_TEST_HOOK_ROOT", "")
			req := Request{
				Dir: dir, Prompt: "Задание: `строка` $(не выполнять)", Model: "модель",
				ContextFile: filepath.Join(dir, "описание.json"), Timeout: 5 * time.Second,
			}
			got, err := c.Launch(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, execgroup.Passed, got.State)
			assert.Contains(t, got.Tail, "\n--model\n"+req.Model+"\n-\n1\n"+req.ContextFile+"\n"+req.Prompt)
			assert.NotContains(t, got.Tail, "--dangerously")
		})
	}
}
