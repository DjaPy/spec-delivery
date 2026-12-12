package vcs_test

import (
	"os"
	"path/filepath"
	"strings"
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

func TestChangeWorktreeScopesBranchesAndBase(t *testing.T) {
	const change = "search"
	tasks := "openspec/changes/" + change + "/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	legacy := filepath.Join(vcstest.TempDir(t), "legacy")
	vcstest.Git(t, main, "worktree", "add", "--quiet", "-b", "change/search", legacy)
	vcstest.Commit(t, legacy, map[string]string{"legacy.txt": "прежняя ветка"})
	legacyCommit := vcstest.Git(t, legacy, "rev-parse", "HEAD")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)

	for _, tc := range []struct{ path, key string }{
		{path: "messages", key: strings.Repeat("ab", 32)},
		{path: "feed", key: strings.Repeat("cd", 32)},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r := repo.WithProject(tc.key).At(main)
			dir := filepath.Join(vcstest.TempDir(t), change)
			branch := "sdd-v2/change/" + tc.key + "/" + change
			ref := "refs/heads/" + branch
			base, err := r.ChangeBase(t.Context(), change)
			require.NoError(t, err)
			assert.Equal(t, vcstest.Git(t, main, "rev-parse", "HEAD"), base)
			assert.Equal(t, branch, r.ChangeBranch(change))
			assert.Equal(t, ref, r.ChangeBranchRef(change))

			wt, err := r.ChangeWorktree(t.Context(), change, dir, tasks)
			require.NoError(t, err)
			assert.Equal(t, vcs.Worktree{Path: dir, Branch: branch, Created: true}, wt)
			assert.NoFileExists(t, filepath.Join(dir, "legacy.txt"))
			assert.NoFileExists(t, filepath.Join(dir, "project.txt"))
			vcstest.Commit(t, dir, map[string]string{"project.txt": tc.path})

			bound, err := r.Worktree(t.Context(), dir)
			require.NoError(t, err)
			assert.Equal(t, ref, bound.ChangeBranchRef(change))
			onBranch, err := bound.OnBranch(t.Context(), ref)
			require.NoError(t, err)
			assert.True(t, onBranch)
			base, err = r.ChangeBase(t.Context(), change)
			require.NoError(t, err)
			assert.Equal(t, vcstest.Git(t, dir, "rev-parse", "HEAD"), base)
			tree, err := r.ChangeBaseTree(t.Context(), change)
			require.NoError(t, err)
			assert.Equal(t, vcstest.Git(t, dir, "rev-parse", "HEAD^{tree}"), tree)

			wt, err = r.ChangeWorktree(t.Context(), change, dir, tasks)
			require.NoError(t, err)
			assert.Equal(t, vcs.Worktree{Path: dir, Branch: branch}, wt)
			_, err = r.ChangeWorktree(t.Context(), change, filepath.Join(dir, "other"), tasks)
			require.ErrorIs(t, err, vcs.ErrBranchBusy)

			vcstest.Git(t, main, "worktree", "remove", dir)
			wt, err = r.ChangeWorktree(t.Context(), change, dir, tasks)
			require.NoError(t, err)
			assert.Equal(t, vcs.Worktree{Path: dir, Branch: branch, Created: true}, wt)
			data, err := os.ReadFile(filepath.Join(dir, "project.txt"))
			require.NoError(t, err)
			assert.Equal(t, tc.path, string(data))
		})
	}
	assert.Equal(t, "refs/heads/change/search", repo.ChangeBranchRef(change))
	assert.Equal(t, legacyCommit, vcstest.Git(t, main, "rev-parse", "refs/heads/change/search"))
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
