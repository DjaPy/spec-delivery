// Package vcstest создаёт git-репозитории для тестов, изолированные от настроек
// машины: глобальный и системный конфиг, личность и HOME не влияют на результат.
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
	dirPerm       = 0o755
	filePerm      = 0o644
)

// Коммиты фикстур делаются с личностью только в аргументах: окружение теста
// остаётся без неё, как на машине, где git не настроен.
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

// Init — репозиторий с одним коммитом из files. Путь без символических ссылок:
// git сообщает реальные пути, а TempDir на macOS лежит за /var → /private/var.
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
	cmd := exec.Command(gitBin, args...) //nolint:gosec // аргументы задают тесты
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	trimmed := strings.TrimSpace(string(out))
	return trimmed
}
