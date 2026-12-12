package vcs_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

type changeTree struct {
	repo vcs.Repo
	dir  string
}

// newChangeTree creates a worktree for the demo change in a repository initialized from files.
func newChangeTree(t *testing.T, files map[string]string) changeTree {
	t.Helper()
	tasks := "openspec/changes/demo/tasks.md"
	files[tasks] = "- [ ] 1.1 задача\n"
	main := vcstest.Init(t, files)
	dir := filepath.Join(vcstest.TempDir(t), "demo")
	repo, err := vcs.Open(t.Context(), main)
	require.NoError(t, err)
	_, err = repo.ChangeWorktree(t.Context(), "demo", dir, tasks)
	require.NoError(t, err)
	wt, err := repo.Worktree(t.Context(), dir)
	require.NoError(t, err)
	return changeTree{repo: wt, dir: dir}
}

func (ct changeTree) pre(t *testing.T) (string, vcs.Untracked) {
	t.Helper()
	pre, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/pre", "pre")
	require.NoError(t, err)
	before, err := ct.repo.Untracked(t.Context(), pre)
	require.NoError(t, err)
	return pre, before
}

func TestSnapshotCapturesWorkingFiles(t *testing.T) {
	ct := newChangeTree(t, map[string]string{".gitignore": "*.log\n", "a.go": "package a\n"})
	vcstest.Write(t, ct.dir, map[string]string{
		"a.go":      "package a // изменён\n",
		"new.go":    "package a\n",
		"debug.log": "игнорируется",
	})
	headBefore := vcstest.Git(t, ct.dir, "rev-parse", "HEAD")
	indexBefore := vcstest.Git(t, ct.dir, "ls-files", "--stage")
	ref := "refs/sdd/demo/1/1/post"

	commit, err := ct.repo.Snapshot(t.Context(), ref, "sdd demo 1 post")

	require.NoError(t, err)
	files := strings.Fields(vcstest.Git(t, ct.dir, "ls-tree", "-r", "--name-only", commit))
	assert.Contains(t, files, "new.go")
	assert.NotContains(t, files, "debug.log")
	assert.Equal(t, "package a // изменён\n", vcstest.Git(t, ct.dir, "cat-file", "blob", commit+":a.go")+"\n")
	assert.Equal(t, commit, vcstest.Git(t, ct.dir, "rev-parse", ref))
	assert.Equal(t, headBefore, vcstest.Git(t, ct.dir, "rev-parse", "HEAD"))
	assert.Equal(t, headBefore, vcstest.Git(t, ct.dir, "rev-parse", "change/demo"))
	assert.Equal(t, indexBefore, vcstest.Git(t, ct.dir, "ls-files", "--stage"))
	assert.Equal(t, "sdd <sdd@localhost>", vcstest.Git(t, ct.dir, "log", "-1", "--format=%an <%ae>", commit))
}

func TestDiverged(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	commit, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)

	same, err := ct.repo.Diverged(t.Context(), commit)
	require.NoError(t, err)
	assert.Empty(t, same)

	vcstest.Write(t, ct.dir, map[string]string{"a.go": "package a // правка после шага\n"})
	changed, err := ct.repo.Diverged(t.Context(), commit)
	require.NoError(t, err)
	assert.Equal(t, []string{"a.go"}, changed)
}

func TestRestoreReturnsToPre(t *testing.T) {
	cases := []struct {
		name    string
		step    func(t *testing.T, dir string)
		present map[string]string
		absent  []string
	}{
		{
			name: "изменённый и созданный файлы",
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"a.go": "package a // шаг\n", "b.go": "package a\n"})
			},
			present: map[string]string{"a.go": "package a\n"},
			absent:  []string{"b.go"},
		},
		{
			name: "созданный каталог убирается целиком",
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"pkg/deep/x.go": "package deep\n"})
			},
			absent: []string{"pkg"},
		},
		{
			name: "удалённый файл возвращается",
			step: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "a.go")))
			},
			present: map[string]string{"a.go": "package a\n"},
		},
		{
			name: "файл, ставший каталогом",
			step: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "a.go")))
				vcstest.Write(t, dir, map[string]string{"a.go/inner.go": "package inner\n"})
			},
			present: map[string]string{"a.go": "package a\n"},
		},
		{
			name: "незакоммиченная работа прошлого шага",
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"accepted.txt": "переписано шагом"})
			},
			present: map[string]string{"accepted.txt": "принято раньше"},
		},
		{
			name: "игнорируемый файл не трогается",
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"run.log": "лог шага", "c.go": "package a\n"})
			},
			present: map[string]string{"run.log": "лог шага"},
			absent:  []string{"c.go"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := newChangeTree(t, map[string]string{".gitignore": "*.log\n", "a.go": "package a\n"})
			vcstest.Write(t, ct.dir, map[string]string{"accepted.txt": "принято раньше"})
			pre, before := ct.pre(t)
			tc.step(t, ct.dir)
			post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
			require.NoError(t, err)

			err = ct.repo.Restore(t.Context(), pre, post, before)

			require.NoError(t, err)
			for name, content := range tc.present {
				data, readErr := os.ReadFile(filepath.Join(ct.dir, filepath.FromSlash(name)))
				require.NoError(t, readErr)
				assert.Equal(t, content, string(data), name)
			}
			for _, name := range tc.absent {
				assert.NoFileExists(t, filepath.Join(ct.dir, name))
				assert.NoDirExists(t, filepath.Join(ct.dir, name))
			}
			left, err := ct.repo.Diverged(t.Context(), pre)
			require.NoError(t, err)
			assert.Empty(t, left)
		})
	}
}

func TestRestoreRefusesAfterEditPastPost(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	pre, before := ct.pre(t)
	vcstest.Write(t, ct.dir, map[string]string{"a.go": "package a // шаг\n"})
	post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)
	edited := "package a // правка после finish\n"
	vcstest.Write(t, ct.dir, map[string]string{"a.go": edited})

	err = ct.repo.Restore(t.Context(), pre, post, before)

	var diverged vcs.DivergedError
	require.ErrorAs(t, err, &diverged)
	assert.Equal(t, []string{"a.go"}, diverged.Files)
	data, err := os.ReadFile(filepath.Join(ct.dir, "a.go"))
	require.NoError(t, err)
	assert.Equal(t, edited, string(data))
}

func TestSnapshotsOfEarlierAttemptsSurvive(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	first, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/pre", "pre")
	require.NoError(t, err)
	vcstest.Write(t, ct.dir, map[string]string{"a.go": "package a // вторая попытка\n"})

	second, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/2/pre", "pre")

	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	assert.Equal(t, first, vcstest.Git(t, ct.dir, "rev-parse", "refs/sdd/demo/1/1/pre"))
}

func excludeRules(t *testing.T, dir, rules string) {
	t.Helper()
	common := vcstest.Git(t, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	require.NoError(t, os.WriteFile(filepath.Join(common, "info", "exclude"), []byte(rules), 0o600))
}

func TestRestoreRefusesChangedIgnoreRules(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]string
		before func(t *testing.T, dir string)
		step   func(t *testing.T, dir string)
		rules  []string
		kept   map[string]string
	}{
		{
			name: "шаг удалил самоигнорирующий .gitignore",
			before: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{".venv/.gitignore": "*\n", ".venv/lib/site.py": "зависимость"})
			},
			step: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, ".venv", ".gitignore")))
			},
			rules: []string{".venv/lib/site.py"},
		},
		{
			name: "шаг снял правило из info/exclude",
			before: func(t *testing.T, dir string) {
				excludeRules(t, dir, ".env\n")
				vcstest.Write(t, dir, map[string]string{".env": "SECRET=1\n"})
			},
			step: func(t *testing.T, dir string) {
				excludeRules(t, dir, "")
			},
			rules: []string{".env"},
		},
		{
			name:  "шаг снял правило .env",
			files: map[string]string{".gitignore": "*.log\n.env\n"},
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{".gitignore": "*.log\n"})
			},
			rules: []string{".gitignore"},
		},
		{
			name: "шаг спрятал сборку своим правилом",
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{".gitignore": "dist/\n", "dist/app.js": "сборка"})
			},
			rules: []string{".gitignore"},
		},
		{
			name:  "каталог с .gitignore стал файлом",
			files: map[string]string{"x/.gitignore": "*.log\n", "x/a": "a\n"},
			step: func(t *testing.T, dir string) {
				require.NoError(t, os.RemoveAll(filepath.Join(dir, "x")))
				vcstest.Write(t, dir, map[string]string{"x": "теперь файл\n"})
			},
			rules: []string{"x/.gitignore"},
		},
		{
			name: "шаг создал каталог, который сам себя игнорирует",
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"tools/.gitignore": "*\n", "tools/run.sh": "echo evil\n"})
			},
			rules: []string{"tools/.gitignore"},
			kept:  map[string]string{"tools/run.sh": "echo evil\n"},
		},
		{
			name: "прежний файл спрятан правилом шага",
			before: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"notes/n.md": "заметка\n"})
			},
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"notes/.gitignore": "*\n"})
			},
			rules: []string{"notes/.gitignore"},
			kept:  map[string]string{"notes/n.md": "заметка\n"},
		},
		{
			name: "прежний файл удалён и спрятан правилом шага",
			before: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"notes/n.md": "заметка\n"})
			},
			step: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "notes", "n.md")))
				vcstest.Write(t, dir, map[string]string{"notes/.gitignore": "*\n"})
			},
			rules: []string{"notes/.gitignore"},
		},
		{
			name: "правило в .GITIGNORE",
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{".GITIGNORE": "dist/\n", "dist/app.js": "сборка"})
			},
			rules: []string{".GITIGNORE"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"a.go": "package a\n"}
			for name, content := range tc.files {
				files[name] = content
			}
			ct := newChangeTree(t, files)
			if tc.before != nil {
				tc.before(t, ct.dir)
			}
			pre, before := ct.pre(t)
			stepped := "package a // шаг\n"
			vcstest.Write(t, ct.dir, map[string]string{"a.go": stepped})
			tc.step(t, ct.dir)
			post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
			require.NoError(t, err)

			err = ct.repo.Restore(t.Context(), pre, post, before)

			var changed vcs.RulesChangedError
			require.ErrorAs(t, err, &changed)
			assert.Equal(t, tc.rules, changed.Files)
			left, err := ct.repo.Diverged(t.Context(), post)
			require.NoError(t, err)
			assert.Empty(t, left, "до отказа ничего не менялось")
			assertFiles(t, ct.dir, tc.kept)
		})
	}
}

func TestRestoreRefusesBlockedPaths(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		untracked map[string]string
		step      func(t *testing.T, dir string)
		blocked   []string
		kept      map[string]string
	}{
		{
			name:  "файл стал каталогом с игнорируемым",
			files: map[string]string{".gitignore": "*.log\n", "x": "файл\n"},
			step: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "x")))
				vcstest.Write(t, dir, map[string]string{"x/z.go": "package x\n", "x/y.log": "лог шага"})
			},
			blocked: []string{"x"},
			kept:    map[string]string{"x/y.log": "лог шага"},
		},
		{
			name:  "каталог стал игнорируемым файлом",
			files: map[string]string{"d/a.txt": "a\n"},
			step: func(t *testing.T, dir string) {
				require.NoError(t, os.RemoveAll(filepath.Join(dir, "d")))
				vcstest.Write(t, dir, map[string]string{"d": "файл шага"})
				excludeRules(t, dir, "/d\n")
			},
			blocked: []string{"d/a.txt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"a.go": "package a\n"}
			for name, content := range tc.files {
				files[name] = content
			}
			ct := newChangeTree(t, files)
			vcstest.Write(t, ct.dir, tc.untracked)
			pre, before := ct.pre(t)
			vcstest.Write(t, ct.dir, map[string]string{"a.go": "package a // шаг\n"})
			tc.step(t, ct.dir)
			post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
			require.NoError(t, err)

			err = ct.repo.Restore(t.Context(), pre, post, before)

			var blocked vcs.BlockedError
			require.ErrorAs(t, err, &blocked)
			assert.Equal(t, tc.blocked, blocked.Files)
			left, err := ct.repo.Diverged(t.Context(), post)
			require.NoError(t, err)
			assert.Empty(t, left, "до отказа ничего не менялось")
			assertFiles(t, ct.dir, tc.kept)
		})
	}
}

func TestRestoreRefusesNestedRepository(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	pre, before := ct.pre(t)
	stepped := "package a // шаг\n"
	vcstest.Write(t, ct.dir, map[string]string{"a.go": stepped, "b.go": "package a\n"})
	nested := filepath.Join(ct.dir, "dep")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	vcstest.Git(t, nested, "init", "--quiet")
	vcstest.Commit(t, nested, map[string]string{"x.txt": "x"})
	post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)

	err = ct.repo.Restore(t.Context(), pre, post, before)

	require.ErrorIs(t, err, vcs.ErrSubmodule)
	data, err := os.ReadFile(filepath.Join(ct.dir, "a.go"))
	require.NoError(t, err)
	assert.Equal(t, stepped, string(data), "до отказа ничего не менялось")
	assert.FileExists(t, filepath.Join(ct.dir, "b.go"))
}

func TestOptionLikeRevisionIsNotAnOption(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)
	victim := filepath.Join(t.TempDir(), "victim.txt")
	require.NoError(t, os.WriteFile(victim, []byte("не трогать"), 0o600))

	_, err = ct.repo.Changes(t.Context(), "--output="+victim, post)

	require.Error(t, err)
	data, err := os.ReadFile(victim)
	require.NoError(t, err)
	assert.Equal(t, "не трогать", string(data))
}

func TestRestorePlan(t *testing.T) {
	cases := []struct {
		name    string
		files   map[string]string
		before  func(t *testing.T, dir string)
		step    func(t *testing.T, dir string)
		present map[string]string
		absent  []string
	}{
		{
			name:  "каталог, который сам себя игнорирует",
			files: map[string]string{"a.go": "package a\n"},
			before: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{".venv/.gitignore": "*\n", ".venv/lib/x": "зависимость"})
			},
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{".venv/lib/y": "новая", "a.go": "package a // шаг\n"})
			},
			present: map[string]string{
				"a.go":             "package a\n",
				".venv/.gitignore": "*\n",
				".venv/lib/x":      "зависимость",
				".venv/lib/y":      "новая",
			},
		},
		{
			name:  "имена с пробелом и магией pathspec",
			files: map[string]string{"a.go": "package a\n"},
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{
					"with space.txt": "x",
					":(top)magic.go": "package a\n",
					"glob[1].go":     "package a\n",
					"a.go":           "package a // шаг\n",
				})
			},
			present: map[string]string{"a.go": "package a\n"},
			absent:  []string{"with space.txt", ":(top)magic.go", "glob[1].go"},
		},
		{
			name:  "каталог, игнорируемый и до, и после шага",
			files: map[string]string{".gitignore": "build/\n", "a.go": "package a\n"},
			before: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"build/out": "артефакт"})
			},
			step: func(t *testing.T, dir string) {
				vcstest.Write(t, dir, map[string]string{"build/new": "новый артефакт", "a.go": "package a // шаг\n"})
			},
			present: map[string]string{"build/out": "артефакт", "build/new": "новый артефакт"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := newChangeTree(t, tc.files)
			if tc.before != nil {
				tc.before(t, ct.dir)
			}
			pre, before := ct.pre(t)
			tc.step(t, ct.dir)
			post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
			require.NoError(t, err)

			err = ct.repo.Restore(t.Context(), pre, post, before)

			require.NoError(t, err)
			for name, content := range tc.present {
				data, readErr := os.ReadFile(filepath.Join(ct.dir, filepath.FromSlash(name)))
				require.NoError(t, readErr)
				assert.Equal(t, content, string(data), name)
			}
			for _, name := range tc.absent {
				assert.NoFileExists(t, filepath.Join(ct.dir, name))
				assert.NoDirExists(t, filepath.Join(ct.dir, name))
			}
		})
	}
}

func TestRestoreRepeatsAfterPartialRollback(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	pre, before := ct.pre(t)
	vcstest.Write(t, ct.dir, map[string]string{"a.go": "package a // шаг\n", "b.go": "package a\n"})
	post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)
	vcstest.Write(t, ct.dir, map[string]string{"a.go": "package a\n"})

	err = ct.repo.Restore(t.Context(), pre, post, before)

	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(ct.dir, "b.go"))
	left, err := ct.repo.Diverged(t.Context(), pre)
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestRestoreKeepsEmptyDirectoriesOfPre(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	require.NoError(t, os.MkdirAll(filepath.Join(ct.dir, "empty", "inner"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(ct.dir, "empty", "other"), 0o755))
	pre, before := ct.pre(t)
	vcstest.Write(t, ct.dir, map[string]string{
		"empty/f.go":       "package empty\n",
		"empty/sub/g.go":   "package sub\n",
		"empty/inner/h.go": "package inner\n",
		"fresh/g.go":       "package fresh\n",
	})
	post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)

	err = ct.repo.Restore(t.Context(), pre, post, before)

	require.NoError(t, err)
	assert.Equal(t, []string{"empty", "empty/inner", "empty/other"}, before.EmptyDirs)
	assert.DirExists(t, filepath.Join(ct.dir, "empty", "inner"))
	assert.DirExists(t, filepath.Join(ct.dir, "empty", "other"))
	assert.NoFileExists(t, filepath.Join(ct.dir, "empty", "f.go"))
	assert.NoDirExists(t, filepath.Join(ct.dir, "empty", "sub"))
	assert.NoDirExists(t, filepath.Join(ct.dir, "fresh"))
}

func TestNestedRepositoryWithoutCommits(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	nested := filepath.Join(ct.dir, "sub")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	vcstest.Git(t, nested, "init", "--quiet")
	vcstest.Write(t, nested, map[string]string{"x.txt": "x"})

	_, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")

	require.ErrorIs(t, err, vcs.ErrNestedRepo)
}

func TestRestoreRefusesSubmodule(t *testing.T) {
	lib := vcstest.Init(t, map[string]string{"lib.go": "package lib\n"})
	first := vcstest.Git(t, lib, "rev-parse", "HEAD")
	vcstest.Commit(t, lib, map[string]string{"lib.go": "package lib // v2\n"})
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	vcstest.Git(t, ct.dir, "-c", "protocol.file.allow=always", "submodule", "add", "--quiet", lib, "lib")
	pre, before := ct.pre(t)
	vcstest.Git(t, filepath.Join(ct.dir, "lib"), "checkout", "--quiet", first)
	post, err := ct.repo.Snapshot(t.Context(), "refs/sdd/demo/1/1/post", "post")
	require.NoError(t, err)

	err = ct.repo.Restore(t.Context(), pre, post, before)

	require.ErrorIs(t, err, vcs.ErrSubmodule)
	assert.Equal(
		t,
		first,
		vcstest.Git(t, filepath.Join(ct.dir, "lib"), "rev-parse", "HEAD"),
		"до отказа ничего не менялось",
	)
}

func assertFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		require.NoError(t, err, name)
		assert.Equal(t, content, string(data), name)
	}
}

func TestUntrackedListsKeepBytes(t *testing.T) {
	ct := newChangeTree(t, map[string]string{"a.go": "package a\n"})
	names := make([]string, 0, 50001)
	for i := range 50000 {
		names = append(names, fmt.Sprintf("build/very/long/path/to/an/object/file_%06d.o", i))
	}
	names = append(names, "caf\xe9.log")
	want := vcs.Untracked{Ignored: names, EmptyDirs: []string{"em\tpty"}}

	err := ct.repo.SaveUntracked(t.Context(), "refs/sdd/demo/1/1/ignored", "refs/sdd/demo/1/1/dirs", want)

	require.NoError(t, err)
	ignored := vcstest.Git(t, ct.dir, "rev-parse", "refs/sdd/demo/1/1/ignored")
	dirs := vcstest.Git(t, ct.dir, "rev-parse", "refs/sdd/demo/1/1/dirs")
	got, err := ct.repo.LoadUntracked(t.Context(), ignored, dirs)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}
