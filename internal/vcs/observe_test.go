package vcs_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestObserveTreeOptionalValuesWithTrace(t *testing.T) {
	for _, state := range []string{"unborn", "detached"} {
		t.Run(state, func(t *testing.T) {
			var dir, head, branch string
			if state == "unborn" {
				vcstest.Isolate(t)
				dir = vcstest.TempDir(t)
				vcstest.Git(t, dir, "init", "--quiet", "--initial-branch=main")
				branch = "refs/heads/main"
			} else {
				dir = vcstest.Init(t, map[string]string{"a.txt": "a"})
				vcstest.Git(t, dir, "switch", "--detach", "--quiet")
				head = vcstest.Git(t, dir, "rev-parse", "HEAD")
			}
			t.Setenv("GIT_TRACE", "1")

			repo, err := vcs.Open(t.Context(), dir)
			require.NoError(t, err, "необязательные ключи Git не заданы")
			observed, err := repo.ObserveTree(t.Context())
			require.NoError(t, err)
			require.Equal(t, head, observed.Head)
			require.Equal(t, branch, observed.Branch)
		})
	}
}

func TestOpenWithInvalidTracedGitConfig(t *testing.T) {
	dir := vcstest.Init(t, map[string]string{"a.txt": "a"})
	config := t.TempDir()
	vcstest.Write(t, config, map[string]string{"bad-config": "[invalid\n"})
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(config, "bad-config"))
	t.Setenv("GIT_TRACE", "1")

	_, err := vcs.Open(t.Context(), dir)

	var gitErr vcs.Error
	require.ErrorAs(t, err, &gitErr)
	require.ErrorContains(t, err, "bad config line")
}
