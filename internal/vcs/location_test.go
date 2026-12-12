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

func TestLocateWorktree(t *testing.T) {
	parent := vcstest.TempDir(t)
	main := filepath.Join(parent, "main checkout ")
	vcstest.Isolate(t)
	vcstest.Git(t, parent, "init", "--quiet", "--initial-branch=main", main)
	project := "projects/search"
	vcstest.Commit(t, main, map[string]string{project + "/README.md": "поиск"})
	linked := filepath.Join(parent, "linked checkout")
	vcstest.Git(t, main, "worktree", "add", "--quiet", "--detach", linked)
	alias := filepath.Join(parent, "alias")
	require.NoError(t, os.Symlink(linked, alias))

	for _, tc := range []struct {
		name     string
		selected string
		worktree string
	}{
		{name: "основное дерево", selected: main, worktree: main},
		{name: "подкаталог связанного дерева", selected: filepath.Join(linked, project), worktree: linked},
		{name: "физический путь связанного дерева", selected: filepath.Join(alias, project), worktree: linked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, err := vcs.Open(t.Context(), tc.selected)
			require.NoError(t, err)

			loc, err := repo.LocateWorktree(t.Context())

			require.NoError(t, err)
			assert.Equal(t, main, loc.Main.Dir())
			assert.Equal(t, tc.worktree, loc.Checkout.Dir())
			onMain, err := loc.Main.OnBranch(t.Context(), "refs/heads/main")
			require.NoError(t, err)
			assert.True(t, onMain)
		})
	}
}

func TestLocateWorktreeRejectsUnverifiedGitFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, main, linked, other string) string
		want  error
	}{
		{
			name: "указатель на основное дерево",
			setup: func(t *testing.T, main, _, other string) string {
				vcstest.Write(t, other, map[string]string{".git": "gitdir: " + filepath.Join(main, ".git") + "\n"})
				return other
			},
			want: vcs.ErrUnlinkedWorktree,
		},
		{
			name: "копия указателя связанного дерева",
			setup: func(t *testing.T, _, linked, other string) string {
				pointer, err := os.ReadFile(filepath.Join(linked, ".git"))
				require.NoError(t, err)
				vcstest.Write(t, other, map[string]string{".git": string(pointer)})
				return other
			},
			want: vcs.ErrUnlinkedWorktree,
		},
		{
			name: "подмена указателем другого связанного дерева",
			setup: func(t *testing.T, main, linked, other string) string {
				vcstest.Git(t, main, "worktree", "add", "--quiet", "--detach", other)
				pointer, err := os.ReadFile(filepath.Join(linked, ".git"))
				require.NoError(t, err)
				vcstest.Write(t, other, map[string]string{".git": string(pointer)})
				return other
			},
			want: vcs.ErrSwappedGit,
		},
		{
			name: "настроенный корень скрывает вложенный указатель",
			setup: func(t *testing.T, main, _, _ string) string {
				vcstest.Git(t, main, "config", "core.worktree", main)
				vcstest.Write(t, main, map[string]string{"nested/.git": "gitdir: ../.git\n"})
				return filepath.Join(main, "nested")
			},
			want: vcs.ErrUnlinkedWorktree,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := vcstest.Init(t, map[string]string{"README.md": "поиск"})
			parent := vcstest.TempDir(t)
			linked := filepath.Join(parent, "linked")
			vcstest.Git(t, main, "worktree", "add", "--quiet", "--detach", linked)
			selected := tc.setup(t, main, linked, filepath.Join(parent, "other"))
			repo, err := vcs.Open(t.Context(), selected)
			require.NoError(t, err)

			loc, err := repo.LocateWorktree(t.Context())

			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, loc)
		})
	}
}

func TestLocateWorktreeRejectsAmbiguousGitPath(t *testing.T) {
	parent := vcstest.TempDir(t)
	name := "checkout\nwith newline"
	main := filepath.Join(parent, name)
	vcstest.Isolate(t)
	vcstest.Git(t, parent, "init", "--quiet", main)
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)

	loc, err := repo.LocateWorktree(t.Context())

	require.ErrorIs(t, err, vcs.ErrUnlinkedWorktree)
	assert.Empty(t, loc)
}
