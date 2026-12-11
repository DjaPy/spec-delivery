package gate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
)

func TestExecutionOwnsChange(t *testing.T) {
	f := newStep(t)
	ctx := t.Context()
	var saved gate.Execution
	err := f.ws.WithExecution(ctx, "demo", func(owner gate.Execution) error {
		saved = owner
		started, startErr := owner.Start(ctx, "1")
		require.NoError(t, startErr)
		assert.Equal(t, gate.StateRunning, started.Attempt.State)

		_, blockedStart := f.ws.Start(ctx, "demo", "1")
		require.ErrorIs(t, blockedStart, gate.ErrBusy)
		_, blockedAbort := f.ws.Abort(ctx, "demo", "1")
		require.ErrorIs(t, blockedAbort, gate.ErrBusy)
		views, readErr := f.ws.List(ctx, nil)
		require.NoError(t, readErr)
		require.Len(t, views, 1)
		assert.Equal(t, gate.StateRunning, views[0].Attempt.State)

		require.NoError(t, f.ws.WithExecution(ctx, "other", func(gate.Execution) error { return nil }))
		f.write(t, map[string]string{"a.go": "package a // результат\n"})
		finished, finishErr := owner.Finish(ctx, "1")
		require.NoError(t, finishErr)
		assert.Equal(t, gate.StatePending, finished.Attempt.State)
		return nil
	})
	require.NoError(t, err)
	_, err = saved.Finish(ctx, "1")
	require.ErrorIs(t, err, gate.ErrBusy)
}
