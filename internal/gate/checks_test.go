package gate_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs"
)

func TestAcceptRequiresFastOrReason(t *testing.T) {
	f := newPending(t)
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, checks.StateUnchecked, view.Checks.Fast)
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")
	require.ErrorContains(t, err, "unchecked")
	view, err = f.ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "обоснование")
	require.NoError(t, err)
	assert.Equal(t, "обоснование", view.Attempt.Reason)
	assert.Contains(t, f.read(t, "openspec/changes/demo/report.md"), "- отклонение: обоснование")
}

func TestAcceptRetryAfterFastChanges(t *testing.T) {
	f := newPending(t)
	view, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	repo, err := vcs.Open(t.Context(), f.main)
	require.NoError(t, err)
	tree, err := repo.CommitTree(t.Context(), view.Attempt.Post)
	require.NoError(t, err)
	now := time.Now().UTC()
	record := checks.Run{
		Level:     checks.LevelFast,
		Tree:      tree,
		TreeAfter: tree,
		State:     checks.StatePassed,
		Started:   now,
		Finished:  now,
		Checks:    []checks.Result{{Name: "test", Run: "true", State: checks.StatePassed, Exited: true}},
	}
	require.NoError(t, f.ws.SaveRun(record))
	file := filepath.Join(f.main, ".sdd", "gates", "demo", "1", "gate.yaml")
	pending, err := os.ReadFile(file)
	require.NoError(t, err)
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, pending, 0o600))
	record.State = checks.StateFailed
	record.Checks[0].State = checks.StateFailed
	record.Checks[0].Exit = 1
	require.NoError(t, f.ws.SaveRun(record))
	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(f.read(t, "openspec/changes/demo/report.md"), "попытка 1\n"))
}
