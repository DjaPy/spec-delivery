package vcs_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestScopedRefRejectsSymbolicTargets(t *testing.T) {
	for _, scenario := range []struct {
		kind  string
		dest  string
		write func(*testing.T, vcs.Repo, string)
	}{
		{"snapshot", "refs/sdd/search/1/1/pre", func(t *testing.T, repo vcs.Repo, ref string) {
			t.Helper()
			_, err := repo.Snapshot(t.Context(), ref, "pre")
			require.ErrorIs(t, err, vcs.ErrSymbolicRef)
		}},
		{"boundary", "refs/sdd-v2/projects/sibling/chain-boundaries/run/ignored", func(t *testing.T, repo vcs.Repo, ref string) {
			t.Helper()
			err := repo.SaveUntracked(t.Context(), ref, ref+"-dirs", vcs.Untracked{Ignored: []string{"cache"}})
			require.ErrorIs(t, err, vcs.ErrSymbolicRef)
		}},
	} {
		t.Run(scenario.kind, func(t *testing.T) {
			dir := vcstest.Init(t, map[string]string{"file": "base"})
			head := vcstest.Git(t, dir, "rev-parse", "HEAD")
			scoped := "refs/sdd-v2/projects/selected/" + scenario.kind
			vcstest.Git(t, dir, "update-ref", scenario.dest, head)
			vcstest.Git(t, dir, "symbolic-ref", scoped, scenario.dest)
			repo, err := vcs.Open(t.Context(), dir)
			require.NoError(t, err)

			_, err = repo.Refs(t.Context(), "refs/sdd-v2/projects/selected/")
			require.ErrorIs(t, err, vcs.ErrSymbolicRef)
			scenario.write(t, repo, scoped)
			require.Equal(t, head, vcstest.Git(t, dir, "rev-parse", scenario.dest))
			require.Equal(t, scenario.dest, vcstest.Git(t, dir, "symbolic-ref", scoped))
		})
	}
}

func TestChangeBaseAndHeadRequireExactDirectBranch(t *testing.T) {
	dir := vcstest.Init(t, map[string]string{"file": "base"})
	repo, err := vcs.Open(t.Context(), dir)
	require.NoError(t, err)
	repo = repo.WithProject(strings.Repeat("a", 64))
	branch := repo.ChangeBranchRef("search")
	other := "refs/heads/change/search"

	vcstest.Git(t, dir, "symbolic-ref", branch, other)
	_, err = repo.ChangeBase(t.Context(), "search")
	require.ErrorIs(t, err, vcs.ErrSymbolicRef)
	vcstest.Git(t, dir, "update-ref", other, "HEAD")
	vcstest.Git(t, dir, "symbolic-ref", "HEAD", branch)
	matches, err := repo.OnBranch(t.Context(), other)
	require.NoError(t, err)
	require.False(t, matches)
	_, err = repo.OnBranch(t.Context(), branch)
	require.ErrorIs(t, err, vcs.ErrSymbolicRef)
}

func TestAdvanceChainDoesNotDereferenceLateAlias(t *testing.T) {
	dir := vcstest.Init(t, map[string]string{"file": "base"})
	base := vcstest.Git(t, dir, "rev-parse", "HEAD")
	tree := vcstest.Git(t, dir, "rev-parse", "HEAD^{tree}")
	next := vcstest.Git(t, dir, "commit-tree", tree, "-p", base, "-m", "переход")
	ref := "refs/heads/sdd-chains-v2/selected/chain"
	target := "refs/heads/sdd-chains-v2/sibling/chain"
	vcstest.Git(t, dir, "update-ref", ref, base)
	vcstest.Git(t, dir, "update-ref", target, base)
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	wrapper := t.TempDir()
	path := filepath.Join(wrapper, "git")
	t.Setenv("TEST_REAL_GIT", git)
	t.Setenv("TEST_REF_NAME", ref)
	t.Setenv("TEST_REF_TARGET", target)
	t.Setenv("PATH", wrapper+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := `#!/bin/sh
for arg in "$@"; do
  if [ "$arg" = update-ref ]; then
    "$TEST_REAL_GIT" symbolic-ref "$TEST_REF_NAME" "$TEST_REF_TARGET" || exit 1
    break
  fi
done
exec "$TEST_REAL_GIT" "$@"
`
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	repo, err := vcs.Open(t.Context(), dir)
	require.NoError(t, err)

	_ = repo.AdvanceChain(t.Context(), ref, base, next)

	require.Equal(t, base, vcstest.Git(t, dir, "rev-parse", target))
}
