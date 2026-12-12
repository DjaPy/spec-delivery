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

func TestOpenRefusesWithoutRepository(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) string
		want  error
	}{
		{
			name: "каталог вне репозитория",
			setup: func(t *testing.T) string {
				vcstest.Isolate(t)
				return vcstest.TempDir(t)
			},
			want: vcs.ErrNotRepo,
		},
		{
			name: "git нет в PATH",
			setup: func(t *testing.T) string {
				dir := vcstest.Init(t, map[string]string{"a.txt": "a"})
				t.Setenv("PATH", t.TempDir())
				return dir
			},
			want: vcs.ErrNoGit,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.setup(t)

			_, err := vcs.Open(t.Context(), dir)

			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestMainTreeFromWorktree(t *testing.T) {
	main := vcstest.Init(t, map[string]string{"a.txt": "a"})
	wt := filepath.Join(vcstest.TempDir(t), "wt")
	vcstest.Git(t, main, "worktree", "add", "--quiet", "-b", "side", wt)
	repo, err := vcs.Open(t.Context(), wt)
	require.NoError(t, err)

	got, err := repo.MainTree(t.Context())

	require.NoError(t, err)
	assert.Equal(t, main, got)
}

func TestCheckRefName(t *testing.T) {
	cases := []struct {
		name   string
		change string
		valid  bool
	}{
		{name: "обычное имя change'а", change: "snapshots-gate", valid: true},
		{name: "пустое имя", change: ""},
		{name: "пробел", change: "two words"},
		{name: "две точки подряд", change: "a..b"},
		{name: "косая черта", change: "a/b"},
		{name: "окончание .lock", change: "demo.lock"},
	}
	dir := vcstest.Init(t, map[string]string{"a.txt": "a"})
	repo, err := vcs.Open(t.Context(), dir)
	require.NoError(t, err)

	scoped := repo.WithProject(strings.Repeat("ab", 32))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, r := range []vcs.Repo{repo, scoped} {
				err := r.CheckRefName(t.Context(), tc.change)
				if tc.valid {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, vcs.ErrBadName)
				}
			}
		})
	}
}

func TestValidHash(t *testing.T) {
	cases := []struct {
		name  string
		hash  string
		valid bool
	}{
		{name: "SHA-1", hash: strings.Repeat("a1", 20), valid: true},
		{name: "SHA-256", hash: strings.Repeat("0f", 32), valid: true},
		{name: "опция git", hash: "--output=/tmp/x"},
		{name: "короткий хеш", hash: "abc1234"},
		{name: "верхний регистр", hash: strings.Repeat("A1", 20)},
		{name: "пустая строка", hash: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.valid, vcs.ValidHash(tc.hash))
		})
	}
}

func TestGitRunsWithoutRepositoryHooks(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	vcstest.Git(t, main, "config", "core.hooksPath", ".hooks")
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := "#!/bin/sh\necho ran >> " + marker + "\n"
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	// The simulated agent writes the hook in the worktree, where Git resolves
	// a relative core.hooksPath.
	file := filepath.Join(dir, ".hooks", "reference-transaction")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(hook), 0o755))
	vcstest.Git(t, dir, "update-ref", "refs/probe", "HEAD")
	require.FileExists(t, marker, "без защиты хук выполняется")
	require.NoError(t, os.Remove(marker))

	wt, err := repo.Worktree(t.Context(), dir)
	require.NoError(t, err)

	_, err = wt.Snapshot(t.Context(), "refs/sdd/demo/1/1/pre", "pre")

	require.NoError(t, err)
	assert.NoFileExists(t, marker)
}

func TestSwappedGitFileInWorktreeIsIgnored(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	wt, err := repo.Worktree(t.Context(), dir)
	require.NoError(t, err)

	// The simulated agent replaces the worktree's .git file with a pointer to
	// another gitdir that contains a filter and an ignore rule.
	fake := filepath.Join(vcstest.TempDir(t), "fake")
	vcstest.Git(t, vcstest.TempDir(t), "init", "--quiet", fake)
	fakeGit := filepath.Join(fake, ".git")
	marker := filepath.Join(t.TempDir(), "filter-ran")
	vcstest.Git(t, fake, "config", "filter.x.clean", "sh -c 'echo ran >> "+marker+"; cat'")
	vcstest.Write(t, fakeGit, map[string]string{
		"info/attributes":         "* filter=x\n",
		"info/exclude":            "secret.sh\n",
		"objects/info/alternates": filepath.Join(main, ".git", "objects") + "\n",
	})
	head := vcstest.Git(t, main, "rev-parse", "change/demo")
	vcstest.Git(t, fake, "update-ref", "HEAD", head)
	vcstest.Write(t, dir, map[string]string{".git": "gitdir: " + fakeGit + "\n", "secret.sh": "echo backdoor\n"})
	vcstest.Git(t, dir, "add", "--all")
	require.FileExists(t, marker, "без защиты git берёт фильтр из подменённого gitdir")
	require.NoError(t, os.Remove(marker))

	commit, err := wt.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")

	require.NoError(t, err)
	assert.NoFileExists(t, marker)
	files := vcstest.Git(t, main, "ls-tree", "-r", "--name-only", commit)
	assert.Contains(t, files, "secret.sh", "исключение из подменённого gitdir не прячет файл")
}

func TestRepositoryExcludesFileIsIgnored(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	global := filepath.Join(t.TempDir(), "ignore")
	require.NoError(t, os.WriteFile(global, []byte(".DS_Store\n"), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	vcstest.Git(t, main, "config", "--global", "core.excludesFile", global)
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	wt, err := repo.Worktree(t.Context(), dir)
	require.NoError(t, err)
	hide := filepath.Join(dir, ".hide")
	agent := map[string]string{".hide": ".hide\nsecret.sh\n", "secret.sh": "echo backdoor\n", ".DS_Store": "x"}
	vcstest.Write(t, dir, agent)
	vcstest.Git(t, dir, "config", "core.excludesFile", hide)

	commit, err := wt.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")

	require.NoError(t, err)
	files := vcstest.Git(t, main, "ls-tree", "-r", "--name-only", commit)
	assert.Contains(t, files, "secret.sh", "core.excludesFile из .git/config не прячет файл")
	assert.NotContains(t, files, ".DS_Store", "глобальный gitignore человека действует")
}

func TestGlobalExcludesFileFromInclude(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	home := t.TempDir()
	ignore := filepath.Join(home, "myignore")
	included := filepath.Join(home, "local.cfg")
	global := filepath.Join(home, "gitconfig")
	vcstest.Write(t, home, map[string]string{
		"myignore":  "*.secret\n",
		"local.cfg": "[core]\n\texcludesFile = " + ignore + "\n",
		"gitconfig": "[include]\n\tpath = " + included + "\n",
	})
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	wt, err := repo.Worktree(t.Context(), dir)
	require.NoError(t, err)
	vcstest.Write(t, dir, map[string]string{"key.secret": "pw\n", "b.go": "package b\n"})

	commit, err := wt.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")

	require.NoError(t, err)
	files := vcstest.Git(t, main, "ls-tree", "-r", "--name-only", commit)
	assert.Contains(t, files, "b.go")
	assert.NotContains(t, files, "key.secret")
}

func TestRepositoryAttributesFileIsIgnored(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n"})
	marker := filepath.Join(t.TempDir(), "filter-ran")
	attributes := filepath.Join(t.TempDir(), "attributes")
	require.NoError(t, os.WriteFile(attributes, []byte("* filter=x\n"), 0o600))
	vcstest.Git(t, main, "config", "filter.x.clean", "sh -c 'echo ran >> "+marker+"; cat'")
	vcstest.Git(t, main, "config", "core.attributesFile", attributes)
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	wt, err := repo.Worktree(t.Context(), dir)
	require.NoError(t, err)
	vcstest.Write(t, dir, map[string]string{"b.go": "package b\n"})
	vcstest.Git(t, dir, "add", "b.go")
	require.FileExists(t, marker, "без защиты git берёт атрибуты из .git/config")
	require.NoError(t, os.Remove(marker))

	_, err = wt.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")

	require.NoError(t, err)
	assert.NoFileExists(t, marker)
}

func TestInheritedRepositoryEnvironmentIsIgnored(t *testing.T) {
	tasks := "openspec/changes/demo/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "- [ ] 1.1\n", "a.go": "package a\n"})
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	wt, err := repo.Worktree(t.Context(), dir)
	require.NoError(t, err)
	vcstest.Write(t, main, map[string]string{"a.go": "package a // правка основного дерева\n"})
	vcstest.Write(t, dir, map[string]string{"b.go": "package a\n"})
	t.Setenv("GIT_DIR", filepath.Join(main, ".git"))
	t.Setenv("GIT_WORK_TREE", main)

	commit, err := wt.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")

	require.NoError(t, err)
	require.NoError(t, os.Unsetenv("GIT_DIR"))
	require.NoError(t, os.Unsetenv("GIT_WORK_TREE"))
	files := vcstest.Git(t, dir, "ls-tree", "-r", "--name-only", commit)
	assert.Contains(t, files, "b.go")
	assert.Equal(t, "package a", vcstest.Git(t, dir, "cat-file", "blob", commit+":a.go"))
}
