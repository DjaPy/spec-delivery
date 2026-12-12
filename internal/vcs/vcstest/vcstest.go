// Package vcstest creates Git repositories for tests. The host's global and
// system Git configuration, commit identity, and HOME do not affect the tests.
package vcstest

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	gitBin        = "git"
	initialBranch = "main"
	dirPerm       = 0o700
	filePerm      = 0o600
)

// Pass the commit identity only as arguments when creating fixture commits.
// The test environment has no identity, as on a machine without Git configured.
var commitIdentity = []string{"-c", "user.name=test", "-c", "user.email=test@example.com"}

var identityEnv = []string{
	"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "EMAIL",
}

func Isolate(t testing.TB) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, key := range identityEnv {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
}

// Init creates a repository with a single commit containing files and returns
// its resolved path. Git reports real paths, and on macOS the temporary
// directory is reached through the /var symlink to /private/var.
func Init(t testing.TB, files map[string]string) string {
	t.Helper()
	Isolate(t)
	dir := TempDir(t)
	Git(t, dir, "init", "--quiet", "--initial-branch="+initialBranch)
	Commit(t, dir, files)
	return dir
}

func TempDir(t testing.TB) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

func Commit(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	Write(t, dir, files)
	Git(t, dir, "add", "--all")
	commit := []string{"commit", "--quiet", "--allow-empty", "--message", "fixture"}
	args := slices.Concat(commitIdentity, commit)
	Git(t, dir, args...)
}

// CommitTree creates a fixture commit object with the fixture identity.
func CommitTree(t testing.TB, dir string, args ...string) string {
	t.Helper()
	return Git(t, dir, slices.Concat(commitIdentity, append([]string{"commit-tree"}, args...))...)
}

func Write(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		file := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), dirPerm))
		require.NoError(t, os.WriteFile(file, []byte(content), filePerm))
	}
}

func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitBin, args...) //nolint:gosec // tests supply the arguments
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	trimmed := strings.TrimSpace(string(out))
	return trimmed
}
