package vcs

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestUserValueWithTrace(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		malformed bool
		cancel    bool
	}{
		{name: "нет значения"},
		{name: "неверный конфиг", malformed: true},
		{name: "отмена", cancel: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := vcstest.Init(t, map[string]string{"a.txt": "a"})
			bin, err := exec.LookPath(GitBinary)
			require.NoError(t, err)
			repo := Repo{bin: bin, dir: dir}
			t.Setenv("GIT_TRACE", "1")
			if scenario.malformed {
				config := t.TempDir()
				vcstest.Write(t, config, map[string]string{"bad-config": "[invalid\n"})
				t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(config, "bad-config"))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if scenario.cancel {
				cancel()
			}

			value, err := repo.userValue(ctx, "core.attributesFile")

			require.Empty(t, value)
			switch {
			case scenario.cancel:
				require.ErrorIs(t, err, context.Canceled)
			case scenario.malformed:
				var gitErr Error
				require.ErrorAs(t, err, &gitErr)
				require.Equal(t, CmdConfig, gitErr.Args[0])
				var exit *exec.ExitError
				require.ErrorAs(t, err, &exit)
				require.Equal(t, 128, exit.ExitCode())
			default:
				require.NoError(t, err)
			}
		})
	}
}
