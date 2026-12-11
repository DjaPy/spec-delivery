package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestStepRunAndShow(t *testing.T) {
	pi := filepath.Join(t.TempDir(), "pi")
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
printf 'новый результат\n' > a.txt
printf 'служебный вывод\n'
case "$SDD_TEST_PI_STATE" in
  failed) exit 7 ;;
  interrupted) sleep 20 ;;
esac
`
	require.NoError(t, os.WriteFile(pi, []byte(script), 0o700))
	t.Setenv("PATH", filepath.Dir(pi)+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tt := range []struct {
		state   gate.RunState
		code    int
		timeout string
	}{
		{gate.RunPending, CodeGatePending, "3s"},
		{gate.RunFailed, CodeRunFailed, "3s"},
		{gate.RunInterrupted, CodeInterrupted, "500ms"},
	} {
		t.Run(string(tt.state), func(t *testing.T) {
			root := runnableProject(t)
			t.Setenv("SDD_TEST_PI_STATE", string(tt.state))
			out, code := run(t, root, "step", "run", "demo", "1", "--agent", "pi", "--json", "--timeout", tt.timeout)
			require.Equal(t, tt.code, code, out)
			var doc struct {
				Schema int `json:"schema"`
				Run    struct {
					ID      string        `json:"id"`
					State   gate.RunState `json:"state"`
					Pending bool          `json:"gatePending"`
					Post    string        `json:"post"`
					Tail    string        `json:"tail"`
				} `json:"run"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &doc))
			assert.Equal(t, 1, doc.Schema)
			assert.Equal(t, tt.state, doc.Run.State)
			assert.True(t, doc.Run.Pending)
			assert.NotEmpty(t, doc.Run.Post)
			assert.Equal(t, "служебный вывод", doc.Run.Tail)
			require.NoError(t, os.Remove(pi))
			shown, code := run(t, root, "run", "show", doc.Run.ID, "--json")
			require.Equal(t, CodeOK, code, shown)
			assert.JSONEq(t, out, shown)
			require.NoError(t, os.WriteFile(pi, []byte(script), 0o700))
		})
	}
}

func TestStepRunInvalidParameters(t *testing.T) {
	root := runnableProject(t)
	for _, args := range [][]string{nil, {"--agent", "unknown"}, {"--agent", "pi", "--timeout", "0s"}} {
		full := append([]string{"step", "run", "demo", "1"}, args...)
		out, code := run(t, root, full...)
		require.Equal(t, CodeUsage, code, out)
	}
	assert.NoDirExists(t, filepath.Join(root, ".sdd", "wt", "demo"))
	_, code := run(t, root, "run", "show", "wrong")
	assert.Equal(t, CodeNotFound, code)
}

func TestStepRunCancellationPreservesAcceptance(t *testing.T) {
	root := runnableProject(t)
	dir := t.TempDir()
	pi := filepath.Join(dir, "pi")
	ready := filepath.Join(dir, "ready")
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
printf 'результат\n' > a.txt
/usr/bin/touch "$SDD_TEST_READY"
sleep 20
`
	require.NoError(t, os.WriteFile(pi, []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SDD_TEST_READY", ready)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := NewRoot("test")
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"step", "run", "demo", "1", "--root", root, "--agent", "pi", "--json"})
	finished := make(chan error, 1)
	go func() { finished <- cmd.ExecuteContext(ctx) }()
	require.Eventually(t, func() bool {
		_, err := os.Stat(ready)
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	cancel()
	err := <-finished
	require.Equal(t, CodeInterrupted, codeOf(err))
	assert.Contains(t, out.String(), `"state": "interrupted"`)
	assert.Contains(t, out.String(), `"gatePending": true`)
}

func TestStepRunCannotWriteRecord(t *testing.T) {
	root := runnableProject(t)
	dir := t.TempDir()
	pi := filepath.Join(dir, "pi")
	require.NoError(t, os.WriteFile(pi, []byte("#!/bin/sh\nprintf '0.84.2\\n'\n"), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	state := filepath.Join(root, ".sdd")
	require.NoError(t, os.Mkdir(state, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(state, "runs"), []byte("файл вместо каталога"), 0o600))
	out, code := run(t, root, "step", "run", "demo", "1", "--agent", "pi", "--json")
	require.Equal(t, CodeIOError, code, out)
	assert.Empty(t, out)
	assert.NoDirExists(t, filepath.Join(state, "wt", "demo"))
}

func runnableProject(t *testing.T) string {
	t.Helper()
	dir := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md":    openTasks,
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"sdd.yaml":                          "checks:\n  fast:\n    - { name: smoke, run: 'true' }\n",
	})
	return dir
}
