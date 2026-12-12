package cli

import (
	"bytes"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/serve/wire"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

// Hold only the observer's index listing. The second CLI and reads on the
// connection continue to use real Git without depending on wall-clock timing.
func holdFirstObservation(t *testing.T, fail bool) (env []string, dir string) {
	t.Helper()
	realGit, err := osexec.LookPath("git")
	require.NoError(t, err)
	dir = t.TempDir()
	script := `#!/bin/sh
case " $* " in
    *" ls-files "*" --stage "*)
        if [ ! -f "$SDD_TEST_OBSERVE/entered" ]; then
            : > "$SDD_TEST_OBSERVE/entered"
            while [ -d "$SDD_TEST_OBSERVE" ] && [ ! -f "$SDD_TEST_OBSERVE/release" ]; do sleep 0.02; done
        fi
        if [ "$SDD_TEST_OBSERVE_FAIL" = "yes" ] && [ ! -f "$SDD_TEST_OBSERVE/recover" ]; then
            printf 'test observer index failure\n' >&2
            exit 2
        fi
        ;;
esac
exec "$SDD_TEST_REAL_GIT" "$@"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700))
	env = []string{
		"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"SDD_TEST_OBSERVE=" + dir, "SDD_TEST_REAL_GIT=" + realGit,
	}
	if fail {
		env = append(env, "SDD_TEST_OBSERVE_FAIL=yes")
	}
	return env, dir
}

func waitForFirstScan(t *testing.T, dir string) {
	t.Helper()
	entered := filepath.Join(dir, "entered")
	require.Eventually(t, func() bool {
		_, err := os.Stat(entered)
		return err == nil
	}, 5*time.Second, 20*time.Millisecond, "наблюдатель не начал чтение индекса")
}

func TestServeSubprocessInitialObservationDoesNotBlockReads(t *testing.T) {
	root := runnableProject(t)
	sdd := newSubprocessSDD(t, root)
	sdd.run(t, "step", "start", "demo", "1")
	worktree := fixtureChangeWorktree(root, "demo")
	vcstest.Write(t, worktree, map[string]string{"a.txt": "первая версия\n"})
	sdd.run(t, "step", "finish", "demo", "1")
	workspace, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, workspace.SaveExecution(gate.NewRunRecord("demo", "1", "pi", "")))

	env, barrier := holdFirstObservation(t, false)
	client := sdd.connect(t, env)
	waitForFirstScan(t, barrier)
	require.Contains(t, string(client.call(t, "status", nil)), `"demo"`)
	project := client.bindScope(t)
	before := readGate(t, client.callScoped(t, "gate/list", nil))
	client.call(t, "initialize", map[string]int{"protocol": 2})
	require.Equal(t, project, client.bindScope(t))
	require.Empty(t, client.events, "первый проход ещё не завершён")

	vcstest.Write(t, worktree, map[string]string{"a.txt": "версия до первого снимка\n"})
	sdd.run(t, "step", "finish", "demo", "1")
	vcstest.Write(t, barrier, map[string]string{"release": ""})
	require.True(t, initialObservation(client.read(t)), "первое уведомление — только перечитывание")
	after := readGate(t, client.callScoped(t, "gate/list", nil))
	require.NotEqual(t, before.Post, after.Post)

	vcstest.Write(t, worktree, map[string]string{"a.txt": "версия после первого снимка\n"})
	sdd.run(t, "step", "finish", "demo", "1")
	updated := readGate(t, client.callScoped(t, "gate/list", nil))
	waitForPendingGate(t, client, updated)
	for _, msg := range client.events {
		require.False(t, initialObservation(msg), "повторный initialize запустил ещё один первый проход")
		if msg.Method == "gate/pending" {
			require.NotContains(t, string(msg.Params), after.Post, "первый снимок не публикует предметные события")
		}
		require.NotEqual(t, "run/progress", msg.Method, "прежняя запись не изменилась")
	}
	client.close(t)
}

func TestServeSubprocessInitialObservationRetriesPartialFailure(t *testing.T) {
	root := runnableProject(t)
	sdd := newSubprocessSDD(t, root)
	env, barrier := holdFirstObservation(t, true)
	client := sdd.connect(t, env)
	waitForFirstScan(t, barrier)
	vcstest.Write(t, barrier, map[string]string{"release": ""})
	require.True(t, initialObservation(client.read(t)))
	require.Contains(t, string(client.call(t, "status", nil)), `"demo"`)
	vcstest.Write(t, barrier, map[string]string{"recover": ""})
	client.event(t, func(msg rpcMessage) bool { return msg.Method == "state/changed" && !initialObservation(msg) })
	client.close(t)
	require.Contains(t, client.stderr.String(), "test observer index failure")
}

func TestServeSubprocessInitialObservationWithFullDiagnostics(t *testing.T) {
	root := runnableProject(t)
	sdd := newSubprocessSDD(t, root)
	config := t.TempDir()
	vcstest.Write(t, config, map[string]string{"bad-config": "[invalid\n"})
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	defer reader.Close()
	defer writer.Close()
	require.NoError(t, writer.SetWriteDeadline(time.Now().Add(200*time.Millisecond)))
	_, err = writer.Write(bytes.Repeat([]byte{'x'}, 1<<20))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	require.NoError(t, writer.SetWriteDeadline(time.Time{}))

	env := []string{"GIT_CONFIG_GLOBAL=" + filepath.Join(config, "bad-config")}
	proc := sdd.startWithDiagnostics(t, env, writer, "serve", "--stdio")
	client := &subprocessRPC{liveSDD: proc, frames: wire.NewReader(proc.stdout)}
	client.call(t, "initialize", map[string]int{"protocol": 2})
	require.True(t, initialObservation(client.read(t)))
	client.close(t)
}

func TestServeSubprocessEOFCancelsInitialObservation(t *testing.T) {
	sdd := newSubprocessSDD(t, runnableProject(t))
	env, barrier := holdFirstObservation(t, false)
	client := sdd.connect(t, env)
	waitForFirstScan(t, barrier)
	client.close(t)
	require.NoFileExists(t, filepath.Join(barrier, "release"))
}
