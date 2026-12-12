package gate

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestExpectedDecisionRechecksScopeAfterLock(t *testing.T) {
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

	unlock, err := ws.lock("demo")
	require.NoError(t, err)
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	before := make(chan struct{})
	changed := make(chan struct{})
	guarded := ws.GuardScope(func(context.Context) error {
		select {
		case <-changed:
			return ErrScopeChanged
		default:
			close(before)
			return nil
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	expected := ExpectedVersion{Attempt: pending.Attempt.Number, Post: pending.Attempt.Post}
	go func() {
		_, decideErr := guarded.DecideExpected(ctx, "demo", "1", expected, StateRolledBack, "", "")
		result <- decideErr
	}()
	select {
	case <-before:
	case <-ctx.Done():
		t.Fatal("запрос не дошёл до проверки области")
	}
	close(changed)
	unlock()
	unlock = nil
	require.ErrorIs(t, <-result, ErrScopeChanged)
	got, err := ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.Equal(t, StatePending, got.Attempt.State)
	require.FileExists(t, started.Worktree+"/a.txt")
}
