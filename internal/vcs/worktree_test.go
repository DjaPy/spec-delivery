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

func TestChangeWorktreeCreatesBranchFromHead(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "## 1. Шаг\n\n- [ ] 1.1 задача\n"})
	vcstest.Write(t, main, map[string]string{"draft.txt": "не закоммичено"})
	statusBefore := vcstest.Git(t, main, "status", "--porcelain")
	head := vcstest.Git(t, main, "rev-parse", "HEAD")
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)

	wt, err := repo.ChangeWorktree(t.Context(), "demo", dir, tasks)

	require.NoError(t, err)
	assert.Equal(t, vcs.Worktree{Path: dir, Branch: "change/demo", Created: true}, wt)
	assert.Equal(t, head, vcstest.Git(t, main, "rev-parse", "change/demo"))
	assert.FileExists(t, filepath.Join(dir, filepath.FromSlash(tasks)))
	assert.Equal(t, statusBefore, vcstest.Git(t, main, "status", "--porcelain"))
	assert.Equal(t, "main", vcstest.Git(t, main, "branch", "--show-current"))
}

func TestChangeWorktreeReusesExisting(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1 задача\n"})
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	work := map[string]string{"work.txt": "работа прошлого шага"}
	vcstest.Write(t, dir, work)

	wt, err := repo.ChangeWorktree(t.Context(), "demo", dir, tasks)

	require.NoError(t, err)
	assert.False(t, wt.Created)
	assert.FileExists(t, filepath.Join(dir, "work.txt"))
}

func TestChangeWorktreeUsesExistingBranch(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1 задача\n"})
	vcstest.Git(t, main, "branch", "change/demo")
	vcstest.Git(t, main, "switch", "--quiet", "change/demo")
	vcstest.Commit(t, main, map[string]string{"on-branch.txt": "коммит ветки"})
	vcstest.Git(t, main, "switch", "--quiet", "main")
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)

	wt, err := repo.ChangeWorktree(t.Context(), "demo", dir, tasks)

	require.NoError(t, err)
	assert.True(t, wt.Created)
	assert.FileExists(t, filepath.Join(dir, "on-branch.txt"))
}

func TestChangeWorktreeRefuses(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, main string)
		want  error
	}{
		{
			name: "change только в рабочем дереве",
			setup: func(t *testing.T, main string) {
				vcstest.Write(t, main, map[string]string{"openspec/changes/demo/tasks.md": "- [ ] 1.1\n"})
			},
			want: vcs.ErrNotCommitted,
		},
		{
			name: "ветка change'а выбрана в основном дереве",
			setup: func(t *testing.T, main string) {
				vcstest.Commit(t, main, map[string]string{"openspec/changes/demo/tasks.md": "- [ ] 1.1\n"})
				vcstest.Git(t, main, "switch", "--quiet", "--create", "change/demo")
			},
			want: vcs.ErrBranchBusy,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := vcstest.Init(t, map[string]string{"a.txt": "a"})
			tc.setup(t, main)
			dir := filepath.Join(vcstest.TempDir(t), "demo")
			repo, err := vcs.Open(t.Context(), main)
			require.NoError(t, err)
			branchesBefore := vcstest.Git(t, main, "branch", "--list")

			_, err = repo.ChangeWorktree(t.Context(), "demo", dir, "openspec/changes/demo/tasks.md")

			require.ErrorIs(t, err, tc.want)
			assert.NoDirExists(t, dir)
			assert.Equal(t, branchesBefore, vcstest.Git(t, main, "branch", "--list"))
		})
	}
}

func TestChangeWorktreeLostDirectory(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(dir))

	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)

	require.ErrorIs(t, err, vcs.ErrLostWorktree)
}

func TestWorktreeWithRelativePaths(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	dir := filepath.Join(main, ".sdd", "wt", "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	admin := vcstest.Git(t, dir, "rev-parse", "--absolute-git-dir")
	toWorktree, err := filepath.Rel(admin, filepath.Join(dir, ".git"))
	require.NoError(t, err)
	toAdmin, err := filepath.Rel(dir, admin)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(admin, "gitdir"), []byte(toWorktree+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+toAdmin+"\n"), 0o600))

	wt, err := repo.Worktree(t.Context(), dir)

	require.NoError(t, err)
	assert.Equal(t, dir, wt.Dir())
	_, err = wt.Snapshot(t.Context(), "refs/sdd/demo/1/1/pre", "pre")
	require.NoError(t, err)
}
