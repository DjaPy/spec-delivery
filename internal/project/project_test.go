package project

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tree(t *testing.T, dirs ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range dirs {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	return root
}

func TestFindRoot(t *testing.T) {
	root := tree(t, "openspec/changes", "internal/deep")

	t.Run("из подкаталога", func(t *testing.T) {
		got, err := FindRoot(filepath.Join(root, "internal", "deep"))
		require.NoError(t, err)
		assert.Equal(t, root, got)
	})

	t.Run("корня нет", func(t *testing.T) {
		start := t.TempDir()
		_, err := FindRoot(start)
		require.ErrorIs(t, err, ErrNoRoot)
		assert.Contains(t, err.Error(), start, "в ошибке указано, откуда начинался поиск")
	})
}

func TestRootDoesNotSearchUpwards(t *testing.T) {
	root := tree(t, "openspec/changes", "sub/inner")

	got, err := Root(root)
	require.NoError(t, err)
	assert.Equal(t, root, got)

	_, err = Root(filepath.Join(root, "sub", "inner"))
	require.ErrorIs(t, err, ErrNoRoot, "--root не уводит поиск к предку")
}

func TestChangeNames(t *testing.T) {
	root := tree(t, "openspec/changes/alpha", "openspec/changes/beta",
		"openspec/changes/archive", "openspec/changes/.hidden", "elsewhere/linked")

	changes := filepath.Join(root, "openspec", "changes")
	require.NoError(t, os.WriteFile(filepath.Join(changes, "notes.md"), []byte("x"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(root, "elsewhere", "linked"), filepath.Join(changes, "linked")))

	names, err := ChangeNames(root)
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha", "beta", "linked"}, names,
		"архив, скрытые каталоги и файлы не считаются change'ами, симлинк считается")
}

func TestChangeNamesReadErrorInProjectLanguage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("под root права доступа не ограничивают чтение")
	}
	root := tree(t, "openspec/changes/alpha")
	changes := filepath.Join(root, "openspec", "changes")
	require.NoError(t, os.Chmod(changes, 0o000))
	t.Cleanup(func() { _ = os.Chmod(changes, 0o755) })

	_, err := ChangeNames(root)

	require.ErrorIs(t, err, fs.ErrPermission)
	assert.Equal(t, "openspec/changes: нет прав на чтение", err.Error())
}

func TestChangeNamesWithoutChangesDir(t *testing.T) {
	names, err := ChangeNames(tree(t, "openspec"))
	require.NoError(t, err)
	assert.Empty(t, names)
}
