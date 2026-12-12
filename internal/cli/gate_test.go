package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

// gitProject commits the demo change because steps require a committed change.
func gitProject(t *testing.T, tasks string) string {
	t.Helper()
	return vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md":    tasks,
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"a.go":                              "package a\n",
	})
}

func run(t *testing.T, root string, args ...string) (stdout string, code int) {
	t.Helper()
	full := slices.Concat(args, []string{"--root", root})
	stdout, code, _ = exec(t, full...)
	return stdout, code
}

func TestStepCommandOutput(t *testing.T) {
	tasks := "## 1. Шаг\n\n- [ ] 1.1 первая\n- [ ] 1.2 вторая\n\n## Review\n\n- [ ] R1 ревью\n"
	root := gitProject(t, tasks)
	wt := fixtureChangeWorktree(root, "demo")

	started, code := run(t, root, "step", "start", "demo", "1")
	require.Equal(t, CodeOK, code, started)
	assert.Contains(t, started, fixtureChangeWorktree("", "demo"))
	assert.Contains(t, started, "попытка 1")

	vcstest.Write(t, wt, map[string]string{
		"a.go":                           "package a // шаг\n",
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [x] 1.1 первая\n- [ ] 1.2 вторая\n\n## Review\n\n- [ ] R1 ревью\n",
	})
	finished, code := run(t, root, "step", "finish", "demo", "1")
	require.Equal(t, CodeOK, code, finished)
	assert.Contains(t, finished, "pending")
	assert.Contains(t, finished, "openspec/changes/demo/tasks.md:4: section-open — ")
}

func TestGateChecksAndReason(t *testing.T) {
	root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")
	pendingStep(t, root)
	out, code := run(t, root, "gate", "show", "demo", "1", "--json")
	require.Equal(t, CodeOK, code, out)
	var doc struct {
		Gates []struct {
			Checks struct {
				Fast string `json:"fast"`
				Full string `json:"full"`
			} `json:"checks"`
			Reason any `json:"reason"`
		} `json:"gates"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	require.Len(t, doc.Gates, 1)
	assert.Equal(t, "unchecked", doc.Gates[0].Checks.Fast)
	assert.Equal(t, "unchecked", doc.Gates[0].Checks.Full)
	assert.Nil(t, doc.Gates[0].Reason)
	_, code = run(t, root, "gate", "accept", "demo", "1")
	assert.Equal(t, CodePreflight, code)
	_, code = run(t, root, "gate", "accept", "demo", "1", "--reason", "")
	assert.Equal(t, CodeUsage, code)
	_, code = run(t, root, "gate", "accept", "demo", "1", "--reason", "обоснование")
	require.Equal(t, CodeOK, code)
	out, code = run(t, root, "gate", "show", "demo", "1", "--json")
	require.Equal(t, CodeOK, code)
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	assert.Equal(t, "обоснование", doc.Gates[0].Reason)
}

func TestGateChecksBeforePost(t *testing.T) {
	root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")
	_, code := run(t, root, "step", "start", "demo", "1")
	require.Equal(t, CodeOK, code)
	out, code := run(t, root, "gate", "show", "demo", "1", "--json")
	require.Equal(t, CodeOK, code, out)
	var doc struct {
		Gates []struct {
			Checks json.RawMessage `json:"checks"`
			Post   json.RawMessage `json:"post"`
		} `json:"gates"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	require.Len(t, doc.Gates, 1)
	assert.JSONEq(t, "null", string(doc.Gates[0].Checks))
	assert.JSONEq(t, "null", string(doc.Gates[0].Post))
}

func TestGateExitCodes(t *testing.T) {
	tasks := "## 1. Первый\n\n- [ ] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n"
	cases := []struct {
		name  string
		setup func(t *testing.T, root string)
		args  []string
		want  int
	}{
		{
			name: "неизвестный шаг",
			args: []string{"step", "start", "demo", "3"},
			want: CodeNotFound,
		},
		{
			name: "неизвестный change",
			args: []string{"step", "start", "missing", "1"},
			want: CodeNotFound,
		},
		{
			name: "шаг уже идёт",
			setup: func(t *testing.T, root string) {
				_, code := run(t, root, "step", "start", "demo", "1")
				require.Equal(t, CodeOK, code)
			},
			args: []string{"step", "start", "demo", "2"},
			want: CodePreflight,
		},
		{
			name: "нерешённый гейт",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
			},
			args: []string{"step", "start", "demo", "2"},
			want: CodeGatePending,
		},
		{
			name: "пустой diff",
			setup: func(t *testing.T, root string) {
				_, code := run(t, root, "step", "start", "demo", "1")
				require.Equal(t, CodeOK, code)
			},
			args: []string{"step", "finish", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "строка комментария за пределами файла",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
			},
			args: []string{"gate", "comment", "demo", "1", "a.go:12", "текст"},
			want: CodeUsage,
		},
		{
			name: "место комментария без строки",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
			},
			args: []string{"gate", "comment", "demo", "1", "a.go", "текст"},
			want: CodeUsage,
		},
		{
			name: "неизвестный вид правки",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
			},
			args: []string{"gate", "refine", "style", "demo", "1"},
			want: CodeUsage,
		},
		{
			name: "решение уже принято",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
				_, code := run(t, root, "gate", "accept", "demo", "1", "--reason", "проверка решения")
				require.Equal(t, CodeOK, code)
			},
			args: []string{"gate", "rollback", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "worktree изменён после finish",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
				wt := fixtureChangeWorktree(root, "demo")
				vcstest.Write(t, wt, map[string]string{"a.go": "package a // правка после finish\n"})
			},
			args: []string{"gate", "accept", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "change не закоммичен",
			setup: func(t *testing.T, root string) {
				vcstest.Write(t, root, map[string]string{"openspec/changes/draft/tasks.md": "## 1. Шаг\n\n- [ ] 1.1\n"})
			},
			args: []string{"step", "start", "draft", "1"},
			want: CodePreflight,
		},
		{
			name: "сбой git",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
				ref := "refs/sdd-v2/projects/" + fixtureScopeKey(".") + "/demo/1/1/post"
				post := vcstest.Git(t, root, "rev-parse", ref)
				require.NoError(t, os.Remove(filepath.Join(root, ".git", "objects", post[:2], post[2:])))
			},
			args: []string{"gate", "show", "demo", "1"},
			want: CodeIOError,
		},
		{
			name: "вложенный репозиторий без коммитов",
			setup: func(t *testing.T, root string) {
				_, code := run(t, root, "step", "start", "demo", "1")
				require.Equal(t, CodeOK, code)
				nested := filepath.Join(fixtureChangeWorktree(root, "demo"), "sub")
				require.NoError(t, os.MkdirAll(nested, 0o755))
				vcstest.Git(t, nested, "init", "--quiet")
				vcstest.Write(t, nested, map[string]string{"x.txt": "x"})
			},
			args: []string{"step", "finish", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "коммит в ветку change'а",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
				wt := fixtureChangeWorktree(root, "demo")
				vcstest.Commit(t, wt, nil)
			},
			args: []string{"gate", "rollback", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "подменённый .git worktree",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
				wt := fixtureChangeWorktree(root, "demo")
				vcstest.Write(t, wt, map[string]string{".git": "gitdir: " + t.TempDir() + "\n"})
			},
			args: []string{"gate", "rollback", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "ссылка вместо .sdd",
			setup: func(t *testing.T, root string) {
				require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(root, ".sdd")))
			},
			args: []string{"step", "start", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "отмена попытки, которая ждёт решения",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
			},
			args: []string{"step", "abort", "demo", "1"},
			want: CodePreflight,
		},
		{
			name: "находки гейта не ошибка",
			setup: func(t *testing.T, root string) {
				_, code := run(t, root, "step", "start", "demo", "1")
				require.Equal(t, CodeOK, code)
				wt := fixtureChangeWorktree(root, "demo")
				vcstest.Write(t, wt, map[string]string{"a.go": "package a // шаг\n"})
			},
			args: []string{"step", "finish", "demo", "1"},
			want: CodeOK,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := gitProject(t, tasks)
			if tc.setup != nil {
				tc.setup(t, root)
			}

			out, code := run(t, root, tc.args...)

			assert.Equal(t, tc.want, code, out)
		})
	}
}

// pendingStep edits a.go in step 1 and leaves its gate pending.
func pendingStep(t *testing.T, root string) {
	t.Helper()
	_, code := run(t, root, "step", "start", "demo", "1")
	require.Equal(t, CodeOK, code)
	wt := fixtureChangeWorktree(root, "demo")
	vcstest.Write(t, wt, map[string]string{"a.go": "package a // шаг\n"})
	_, code = run(t, root, "step", "finish", "demo", "1")
	require.Equal(t, CodeOK, code)
}

func TestStepWithoutGit(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{
			name: "git нет в PATH",
			setup: func(t *testing.T) string {
				root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")
				t.Setenv("PATH", t.TempDir())
				return root
			},
		},
		{
			name: "проект вне git-репозитория",
			setup: func(t *testing.T) string {
				vcstest.Isolate(t)
				return fixture(t, map[string]string{"demo": "## 1. Шаг\n\n- [ ] 1.1 задача\n"})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.setup(t)

			out, code := run(t, root, "step", "start", "demo", "1")
			require.Equal(t, CodePreflight, code, out)

			_, code = run(t, root, "status")
			assert.Equal(t, CodeOK, code)
		})
	}
}

func TestGateListAndShow(t *testing.T) {
	tasks := "## 1. Первый\n\n- [ ] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n"
	root := gitProject(t, tasks)
	wt := fixtureChangeWorktree(root, "demo")
	pendingStep(t, root)
	_, code := run(t, root, "gate", "accept", "demo", "1", "--reason", "проверка списка")
	require.Equal(t, CodeOK, code)
	_, code = run(t, root, "step", "start", "demo", "2")
	require.Equal(t, CodeOK, code)
	vcstest.Write(t, wt, map[string]string{"b.go": "package a\n"})
	_, code = run(t, root, "step", "finish", "demo", "2")
	require.Equal(t, CodeOK, code)

	list, code := run(t, root, "gate", "list")
	require.Equal(t, CodeOK, code)
	lines := strings.Split(strings.TrimSpace(list), "\n")
	require.Len(t, lines, 2)
	assert.Regexp(t, `^demo\s+1\s+accepted\s`, lines[0])
	assert.Regexp(t, `^demo\s+2\s+pending\s`, lines[1])

	show, code := run(t, root, "gate", "show", "demo", "2")
	require.Equal(t, CodeOK, code)
	diff := regexp.MustCompile(`git diff ([0-9a-f]+) ([0-9a-f]+)`).FindStringSubmatch(show)
	require.NotNil(t, diff, show)
	shown := vcstest.Git(t, root, "diff", diff[1], diff[2])
	assert.Contains(t, shown, "b.go")
}

func TestGateJSON(t *testing.T) {
	root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")

	empty, code := run(t, root, "gate", "list", "--json")
	require.Equal(t, CodeOK, code)
	assert.Contains(t, empty, `"gates": []`)

	pendingStep(t, root)
	out, code := run(t, root, "gate", "show", "demo", "1", "--json")
	require.Equal(t, CodeOK, code)

	var doc struct {
		Schema int `json:"schema"`
		Gates  []struct {
			State    string          `json:"state"`
			Refine   json.RawMessage `json:"refine"`
			Pre      string          `json:"pre"`
			Post     string          `json:"post"`
			Files    []any           `json:"files"`
			Findings []any           `json:"findings"`
			Comments []any           `json:"comments"`
		} `json:"gates"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	assert.Equal(t, 1, doc.Schema)
	require.Len(t, doc.Gates, 1)
	g := doc.Gates[0]
	assert.Equal(t, "pending", g.State)
	assert.JSONEq(t, "null", string(g.Refine))
	assert.NotEmpty(t, g.Pre)
	assert.NotEmpty(t, g.Post)
	assert.Len(t, g.Files, 1)
	assert.NotNil(t, g.Comments, "пустой набор — массив, а не null")
}

func TestStepAndGateEndToEnd(t *testing.T) {
	tasks := "## 1. Первый\n\n- [ ] 1.1 задача\n\n## 2. Второй\n\n- [ ] 2.1 задача\n\n## Review\n\n- [ ] R1 ревью\n"
	tasksFile := "openspec/changes/demo/tasks.md"
	const checkConfig = `checks:
  fast:
    - { name: smoke, run: 'test -s a.go' }
  full:
    - { name: final, run: 'test -s openspec/changes/demo/report.md' }
`
	root := vcstest.Init(t, map[string]string{
		tasksFile:                           tasks,
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"a.go":                              "package a\n",
		"docs/README.md":                    "# Demo\n",
		"sdd.yaml":                          checkConfig,
	})
	wt := fixtureChangeWorktree(root, "demo")
	wtSubdir := filepath.Join(wt, "docs")
	mainSubdir := filepath.Join(root, "docs")
	statusBefore := vcstest.Git(t, root, "status", "--porcelain")
	headBefore := vcstest.Git(t, root, "rev-parse", "HEAD")

	binDir := t.TempDir()
	const pi = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
printf 'package a\n\nfunc A() {}\n' > a.go
`
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "pi"), []byte(pi), 0o700))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	sdd := newSubprocessSDD(t, root)
	// Use the built binary but bypass the subprocess helper's explicit --root:
	// both the main checkout and the managed worktree must resolve from cwd.
	runAt := func(dir string, want int, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := osexec.CommandContext(ctx, sdd.bin, args...)
		cmd.Dir = dir
		cmd.WaitDelay = time.Second
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		require.NoError(t, ctx.Err(), "%v: %s", args, stderr.String())
		require.NotNil(t, cmd.ProcessState, "%v: %v", args, err)
		require.Equal(t, want, cmd.ProcessState.ExitCode(), "%v: %v\nstdout: %s\nstderr: %s", args, err, out, &stderr)
		if want == CodeOK {
			require.NoError(t, err)
		}
		return string(out)
	}
	main := func(args ...string) string {
		t.Helper()
		return runAt(mainSubdir, CodeOK, args...)
	}

	assert.Contains(t, main("status"), "demo")
	runOut := runAt(mainSubdir, CodeGatePending, "step", "run", "demo", "1", "--agent", "pi", "--json")
	var runDoc subprocessRunDoc
	require.NoError(t, json.Unmarshal([]byte(runOut), &runDoc))
	require.NotEmpty(t, runDoc.Run.ID)
	assert.Equal(t, gate.RunPending, runDoc.Run.State)
	assert.True(t, runDoc.Run.Pending)

	shown := main("gate", "show", "demo", "1")
	assert.Contains(t, shown, "M a.go")
	assert.Contains(t, shown, "git diff ")
	main("gate", "comment", "demo", "1", "a.go:3", "нужна", "документация")
	main("gate", "refine", "code", "demo", "1")
	assert.Equal(t, "package a\n", readFile(t, wt, "a.go"))

	retry := main("step", "start", "demo", "1")
	assert.Contains(t, retry, "попытка 2")
	assert.Contains(t, retry, "вход refine: code")
	assert.Contains(t, retry, "a.go:3: нужна документация (из попытки 1)")
	current := readGate(t, []byte(main("gate", "show", "demo", "1", "--json")))
	require.Len(t, current.Comments, 1)
	assert.Equal(t, 1, current.Comments[0].From)
	marked := strings.Replace(tasks, "- [ ] 1.1", "- [x] 1.1", 1)
	vcstest.Write(
		t,
		wt,
		map[string]string{"a.go": "package a\n\n// A документирована.\nfunc A() {}\n", tasksFile: marked},
	)
	main("step", "finish", "demo", "1")
	assert.Contains(t, runAt(wtSubdir, CodeOK, "check", "fast"), "passed")
	main("gate", "accept", "demo", "1")

	main("step", "start", "demo", "2")
	vcstest.Write(t, wt, map[string]string{"b.go": "package a\n"})
	main("step", "finish", "demo", "2")
	runAt(wtSubdir, CodeOK, "gate", "rollback", "demo", "2")
	assert.Contains(t, runAt(wtSubdir, CodeOK, "check", "full"), "passed")
	assert.JSONEq(t, runOut, main("run", "show", runDoc.Run.ID, "--json"))

	report := readFile(t, wt, "openspec/changes/demo/report.md")
	assert.Contains(t, report, "## 1. Первый — accepted")
	assert.Contains(t, report, "попытка 2")
	assert.NotContains(t, report, "2. Второй")
	assert.NoFileExists(t, filepath.Join(wt, "b.go"))
	key := fixtureScopeKey(".")
	prefix := "refs/sdd-v2/projects/" + key + "/demo/"
	refs := vcstest.Git(t, root, "for-each-ref", "--format=%(refname)", prefix)
	for _, ref := range []string{"1/1/pre", "1/1/post", "1/2/post", "2/1/post"} {
		assert.Contains(t, refs, prefix+ref)
	}
	assert.Equal(t, statusBefore, vcstest.Git(t, root, "status", "--porcelain"))
	assert.Equal(t, headBefore, vcstest.Git(t, root, "rev-parse", "HEAD"))
	assert.Equal(t, headBefore, vcstest.Git(t, root, "rev-parse", "refs/heads/sdd-v2/change/"+key+"/demo"))
}

func mustRun(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, code := run(t, root, args...)
	require.Equal(t, CodeOK, code, out)
	return out
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	require.NoError(t, err)
	return string(data)
}

// replacePre replaces the pre hash in the step 1 gate file to simulate an edit
// made outside sdd.
func replacePre(t *testing.T, root, pre string) {
	t.Helper()
	file := filepath.Join(fixtureScopePath(root, "."), "gates", "demo", "1", "gate.yaml")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	hash := regexp.MustCompile(`pre: [0-9a-f]+`)
	changed := hash.ReplaceAllLiteralString(string(data), "pre: "+pre)
	require.NotEqual(t, string(data), changed)
	require.NoError(t, os.WriteFile(file, []byte(changed), 0o600))
}

func TestErrorTextHasNoControlCharacters(t *testing.T) {
	rtl := string(rune(0x202e))
	cases := []struct {
		name  string
		setup func(t *testing.T, root string)
		args  []string
		want  int
	}{
		{
			name: "имя файла из worktree",
			setup: func(t *testing.T, root string) {
				pendingStep(t, root)
				wt := fixtureChangeWorktree(root, "demo")
				vcstest.Write(t, wt, map[string]string{"evil\x1b]0;TITLE\a" + rtl + ".go": "package a\n"})
			},
			args: []string{"gate", "accept", "demo", "1"},
			want: CodePreflight,
		},
		{
			name:  "имя change'а из аргумента",
			setup: func(*testing.T, string) {},
			args:  []string{"step", "start", "evil\x1b]0;TITLE\a" + rtl, "1"},
			want:  CodeNotFound,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")
			tc.setup(t, root)
			args := slices.Concat(tc.args, []string{"--root", root})

			_, code, err := exec(t, args...)

			require.Equal(t, tc.want, code)
			require.Error(t, err)
			for _, hidden := range []string{"\x1b", "\a", rtl} {
				assert.NotContains(t, err.Error(), hidden)
			}
		})
	}
}

func TestTamperedGateDoesNotReachGit(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "список", args: []string{"gate", "list"}},
		{name: "показ шага", args: []string{"gate", "show", "demo", "1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")
			pendingStep(t, root)
			victim := filepath.Join(t.TempDir(), "victim.txt")
			require.NoError(t, os.WriteFile(victim, []byte("не трогать"), 0o600))
			replacePre(t, root, "--output="+victim)

			out, code := run(t, root, tc.args...)

			assert.Equal(t, CodeReadError, code, out)
			data, err := os.ReadFile(victim)
			require.NoError(t, err)
			assert.Equal(t, "не трогать", string(data))
		})
	}
}

func TestShowMarksCarriedComments(t *testing.T) {
	root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")
	pendingStep(t, root)
	mustRun(t, root, "gate", "comment", "demo", "1", "a.go:1", "переделать")
	mustRun(t, root, "gate", "refine", "code", "demo", "1")
	mustRun(t, root, "step", "start", "demo", "1")

	shown := mustRun(t, root, "gate", "show", "demo", "1")

	assert.Contains(t, shown, "a.go:1: переделать (из попытки 1)")
}

func TestWorktreePathFromProjectSubdirectory(t *testing.T) {
	cases := []struct {
		name string
		dir  func(t *testing.T, proj string) string
	}{
		{
			name: "подкаталог проекта",
			dir:  func(_ *testing.T, proj string) string { return proj },
		},
		{
			name: "каталог за символической ссылкой",
			dir: func(t *testing.T, proj string) string {
				link := filepath.Join(t.TempDir(), "proj")
				require.NoError(t, os.Symlink(proj, link))
				return link
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := vcstest.Init(t, map[string]string{
				"proj/openspec/changes/demo/tasks.md":    "## 1. Шаг\n\n- [ ] 1.1 задача\n",
				"proj/openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
			})
			dir := tc.dir(t, filepath.Join(main, "proj"))
			t.Chdir(dir)

			stdout, code, err := exec(t, "step", "start", "demo", "1")

			require.Equal(t, CodeOK, code, err)
			worktree := filepath.Join(fixtureScopePath("", "proj"), "wt", "demo")
			assert.Contains(t, stdout, "worktree: "+filepath.Join("..", worktree))
		})
	}
}
