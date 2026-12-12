//go:build unix && !solaris

package gate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestWaitingDecisionDoesNotFollowReplacementLock(t *testing.T) {
	root := vcstest.Init(t, map[string]string{"openspec/.keep": ""})
	ws, err := Open(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, ws.ensureState())
	unlock, err := ws.lock("demo")
	require.NoError(t, err)
	defer unlock()
	waiting, err := ws.openChangeLock("demo")
	require.NoError(t, err)
	defer waiting.close()

	entered := make(chan struct{})
	allow := make(chan struct{})
	result := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		first := true
		result <- waiting.acquire(ctx, true, func() error {
			verifyErr := ws.verifyChangeLock("demo", waiting)
			if first {
				first = false
				close(entered)
				select {
				case <-allow:
				case <-ctx.Done():
				}
			}
			return verifyErr
		})
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("запрос не дошёл до блокировки")
	}
	path := filepath.Join(ws.state, changeDir("demo"), lockFile)
	require.NoError(t, os.Rename(path, path+".old"))
	require.NoError(t, os.WriteFile(path, nil, filePerm))
	close(allow)
	require.ErrorIs(t, <-result, ErrScopeChanged)
}

func TestExpectedDecisionRechecksHeldLockAfterScopeGuard(t *testing.T) {
	root := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
	})
	ws, err := Open(t.Context(), root)
	require.NoError(t, err)
	started, err := ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	vcstest.Write(t, started.Worktree, map[string]string{"a.txt": "правка\n"})
	pending, err := ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)

	calls := 0
	guarded := ws.GuardScope(func(context.Context) error {
		calls++
		if calls == 2 {
			path := filepath.Join(ws.state, changeDir("demo"), lockFile)
			require.NoError(t, os.Rename(path, path+".old"))
			require.NoError(t, os.WriteFile(path, nil, filePerm))
		}
		return nil
	})
	expected := ExpectedVersion{Attempt: pending.Attempt.Number, Post: pending.Attempt.Post}
	_, err = guarded.DecideExpected(t.Context(), "demo", "1", expected, StateRolledBack, "", "")
	require.ErrorIs(t, err, ErrScopeChanged)
	require.Equal(t, 2, calls)
	got, err := ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.Equal(t, StatePending, got.Attempt.State)
	require.FileExists(t, filepath.Join(started.Worktree, "a.txt"))
}
