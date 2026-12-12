package ops_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/ops"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestStatusLegacyErrors(t *testing.T) {
	root := t.TempDir()
	vcstest.Write(t, root, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
		"sdd.yaml":                       "checks: [\n",
	})

	_, err := ops.Status(t.Context(), root, "missing")
	var missing ops.NotFoundError
	require.ErrorAs(t, err, &missing)
	assert.Equal(t, []string{"demo"}, missing.Known)
	assert.Equal(t, ops.CodeNotFound, ops.Code(err))

	_, err = ops.Status(t.Context(), root, "demo")
	require.ErrorIs(t, err, ops.ErrRead)
	require.ErrorContains(t, err, "конфиг проверок испорчен")
	assert.Equal(t, ops.CodeReadError, ops.Code(err))
}

func TestLegacyRootErrorsPreserveReadCause(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Symlink(project.OpenSpecDir, filepath.Join(root, project.OpenSpecDir)))

	_, statusErr := ops.Status(t.Context(), root, "demo")
	_, featureErr := ops.FeatureStatus(t.Context(), root, "demo")
	_, runErr := ops.RunShow(t.Context(), root, "demo")
	for _, err := range []error{statusErr, featureErr, runErr} {
		var readErr project.ReadError
		require.ErrorAs(t, err, &readErr)
		assert.Equal(t, ops.CodeNoRoot, ops.Code(err))
	}
}

func TestFeatureAndRunReadErrorsPreserveCause(t *testing.T) {
	root := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
		"features/demo/context.md/bad":   "context.md должен быть файлом\n",
	})
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	_, err = ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	record := gate.NewRunRecord("demo", "1", "pi", "")
	vcstest.Write(t, ws.Scope().StatePath(), map[string]string{"runs/" + record.ID + ".yaml": "[\n"})

	_, featureErr := ops.FeatureStatus(t.Context(), root, "demo")
	_, runErr := ops.RunShow(t.Context(), root, record.ID)
	for _, err := range []error{featureErr, runErr} {
		var readErr project.ReadError
		require.ErrorAs(t, err, &readErr)
		assert.Equal(t, ops.CodeReadError, ops.Code(err))
	}
}

func TestRunShowUsesCanonicalWorkspaceRoot(t *testing.T) {
	root := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
	})
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	view, err := ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	record := gate.NewRunRecord("demo", "1", "pi", "")
	require.NoError(t, ws.SaveExecution(record))

	shown, err := ops.RunShow(t.Context(), view.Worktree, record.ID)

	require.NoError(t, err)
	require.NotNil(t, shown.Step)
	assert.Equal(t, record.ID, shown.Step.ID)
	assert.Equal(t, ws.Root(), shown.Root)
	assert.NotEqual(t, view.Worktree, shown.Root)
}
