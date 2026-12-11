package vcs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestReviewSnapshotIgnoresStagedReportOutsideHead(t *testing.T) {
	dir := vcstest.Init(t, map[string]string{".gitignore": "review.md\n"})
	vcstest.Write(t, dir, map[string]string{"review.md": "отчёт\n"})
	vcstest.Git(t, dir, "add", "-f", "review.md")
	ctx := t.Context()
	repo, err := vcs.Open(ctx, dir)
	require.NoError(t, err)

	ignored, err := repo.IgnoredBySnapshot(ctx, "review.md")
	require.NoError(t, err)
	assert.True(t, ignored)

	vcstest.Commit(t, dir, nil)
	vcstest.Git(t, dir, "rm", "--cached", "review.md")
	ignored, err = repo.IgnoredBySnapshot(ctx, "review.md")
	require.NoError(t, err)
	assert.False(t, ignored)
}

func TestReviewSnapshotCopiesExactTree(t *testing.T) {
	dir := vcstest.Init(t, map[string]string{
		"a.txt":          "исходный файл\n",
		".gitattributes": "a.txt export-ignore\n",
	})
	ctx := t.Context()
	repo, err := vcs.Open(ctx, dir)
	require.NoError(t, err)
	vcstest.Write(t, dir, map[string]string{"a.txt": "проверяемый файл\n", "новый.txt": "новый\n"})
	require.NoError(t, os.Symlink("a.txt", filepath.Join(dir, "link")))
	commit, err := repo.Snapshot(ctx, "refs/sdd/testing/review", "снимок")
	require.NoError(t, err)
	vcstest.Write(t, dir, map[string]string{"a.txt": "поздняя правка\n"})

	snapshot, err := repo.ReviewSnapshot(ctx, commit)
	require.NoError(t, err)
	tree, err := repo.CommitTree(ctx, commit)
	require.NoError(t, err)
	assert.Equal(t, tree, snapshot.Tree)
	for range 3 {
		copyDir := t.TempDir()
		require.NoError(t, snapshot.Materialize(copyDir))
		data, err := os.ReadFile(filepath.Join(copyDir, "project", "a.txt"))
		require.NoError(t, err)
		assert.Equal(t, "проверяемый файл\n", string(data))
		assert.FileExists(t, filepath.Join(copyDir, "project", "новый.txt"))
		assert.NoFileExists(t, filepath.Join(copyDir, "project", ".git"))
		assert.NoDirExists(t, filepath.Join(copyDir, "project", ".git"))
		target, err := os.Readlink(filepath.Join(copyDir, "project", "link"))
		require.NoError(t, err)
		assert.Equal(t, "a.txt", target)
		delta, err := os.ReadFile(filepath.Join(copyDir, "inputs", "change.diff"))
		require.NoError(t, err)
		assert.Contains(t, string(delta), "-исходный файл\n+проверяемый файл")
	}
}
