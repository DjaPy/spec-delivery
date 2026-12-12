package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/djapy/spec-delivery/internal/execgroup"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/review"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestReviewFailuresPreserveDiagnostics(t *testing.T) {
	for _, scenario := range []struct {
		mode   string
		code   int
		reason string
	}{
		{"broken", CodeRunFailed, "недопустимый JSON"},
		{"missing", CodeRunFailed, "result.json"},
		{"bad-link", CodeRunFailed, "недопустимая находка"},
		{"changed", CodeRunFailed, "рабочая копия изменилась"},
		{"ignored", CodeRunFailed, "Git игнорирует"},
		{"timeout", CodeInterrupted, "истекло ограничение времени"},
	} {
		t.Run(scenario.mode, func(t *testing.T) {
			root := reviewFixture(t)
			t.Setenv("SDD_TEST_REVIEW_MODE", scenario.mode)
			if scenario.mode == "ignored" {
				vcstest.Git(t, root, "rm", "openspec/changes/demo/review.md")
				vcstest.Commit(t, root, map[string]string{".gitignore": "review.md\n"})
			}
			out, code, err := exec(t, "step", "run", "demo", "review", "--agent", "pi",
				"--timeout", "800ms", "--root", root, "--json")
			require.Equal(t, scenario.code, code, out)
			require.ErrorContains(t, err, scenario.reason)
			record := reviewRunOutput(t, out)
			assert.Contains(t, record.Reason, scenario.reason)
			assert.False(t, record.Pending)
			saved := reviewRecordFile(root, record.ID)
			require.FileExists(t, saved)
			data, err := os.ReadFile(saved)
			require.NoError(t, err)
			var results review.Record
			require.NoError(t, yaml.Unmarshal(data, &results))
			assert.Equal(t, review.Code, results.Outcomes[1].Direction)
			if scenario.mode != "timeout" {
				for _, index := range []int{0, 2} {
					assert.Equal(t, execgroup.Passed, results.Outcomes[index].State)
					assert.NotNil(t, results.Outcomes[index].Report)
				}
			}
			work := reviewWorktree(root)
			if scenario.mode == "ignored" {
				assert.NoFileExists(t, filepath.Join(work, "review.md"))
			} else {
				assert.Equal(t, "# История\n", reviewRead(t, work, "review.md"))
			}
			assert.Contains(t, reviewRead(t, work, "tasks.md"), "- [ ] R1 Проверка")
		})
	}
}

func TestReviewAfterFixes(t *testing.T) {
	for _, mode := range []string{"success", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			root := reviewFixture(t)
			const tasks = "openspec/changes/demo/tasks.md"
			if mode == "timeout" {
				prefilled := strings.Replace(reviewRead(t, root, tasks), "[ ] F2", "[x] F2", 1)
				vcstest.Commit(t, root, map[string]string{tasks: prefilled})
			}
			_, checkCode := run(t, root, "check", "fast")
			require.Equal(t, CodeOK, checkCode)
			t.Setenv("SDD_TEST_REVIEW_EXPECT_CHECKS", "yes")
			first := applyRecord(t, root, CodeGatePending)
			require.Equal(t, "review", first.Step)
			initial := reviewRead(t, reviewWorktree(root), "review.md")
			assert.Contains(t, initial, "# История")
			assert.Contains(t, initial, "Исходная находка")
			assert.Contains(t, reviewRead(t, reviewWorktree(root), "tasks.md"), "- [x] R1 Проверка")
			t.Setenv("GIT_COMMITTER_DATE", "2001-01-01T00:00:00Z")
			_, finishCode := run(t, root, "step", "finish", "demo", "review")
			require.Equal(t, CodeOK, finishCode)
			ws, err := gate.Open(t.Context(), root)
			require.NoError(t, err)
			shownReview, err := ws.Show(t.Context(), "demo", "review")
			require.NoError(t, err)
			assert.NotEqual(t, first.Post, shownReview.Attempt.Post)
			_, code := run(t, root, "gate", "accept", "demo", "review")
			require.Equal(t, CodeOK, code)

			t.Setenv("SDD_TEST_REVIEW_MODE", mode)
			want := CodeGatePending
			if mode == "timeout" {
				want = CodeInterrupted
			}
			out, code := run(t, root, "apply", "demo", "--agent", "pi", "--timeout", "800ms", "--json")
			require.Equal(t, want, code, out)
			second := reviewRunOutput(t, out)
			assert.True(t, second.Pending)
			assert.Contains(t, reviewRead(t, reviewWorktree(root), "tasks.md"), "- [x] F1 Исправить")
			assert.Contains(t, reviewRead(t, root, "prompt.txt"), "Исходная находка")
			assert.Contains(t, reviewRead(t, root, "prompt.txt"), first.ID)
			state, err := os.ReadFile(reviewRecordFile(root, second.ID))
			require.NoError(t, err)
			assert.Contains(t, string(state), "previous: "+first.ID)
			assert.FileExists(t, reviewRecordFile(root, first.ID))

			if mode == "timeout" {
				assert.Contains(t, reviewRead(t, reviewWorktree(root), "tasks.md"), "- [ ] F2 Re-run")
				assert.Equal(t, initial, reviewRead(t, reviewWorktree(root), "review.md"))
				assert.Equal(
					t,
					"initial\nreview\nfixed\n",
					reviewRead(t, os.Getenv("SDD_TEST_REVIEW_LOG_DIR"), "fast.log"),
				)
				return
			}
			assert.Contains(t, reviewRead(t, reviewWorktree(root), "tasks.md"), "- [x] F2 Re-run")
			assert.Contains(t, reviewRead(t, reviewWorktree(root), "review.md"), "Предыдущая проверка: `"+first.ID+"`")
			fast := reviewRead(t, os.Getenv("SDD_TEST_REVIEW_LOG_DIR"), "fast.log")
			assert.Equal(t, "initial\nreview\nfixed\nrepeat\n", fast)
			shown, code := run(t, root, "run", "show", second.ID)
			require.Equal(t, CodeOK, code)
			assert.Contains(t, shown, reviewRecordFile("", second.ID))
			_, code = run(t, root, "gate", "rollback", "demo", "fixes")
			require.Equal(t, CodeOK, code)
			assert.Equal(t, initial, reviewRead(t, reviewWorktree(root), "review.md"))
			assert.Contains(t, reviewRead(t, reviewWorktree(root), "tasks.md"), "- [ ] F2 Re-run")
		})
	}
}

func TestMonorepoReviewReadsOwnChecks(t *testing.T) {
	const (
		messages = "projects/messages"
		feed     = "projects/feed"
		change   = "openspec/changes/search"
	)
	files := map[string]string{}
	for _, tc := range []struct{ projectPath, check string }{{messages, "messages-fast"}, {feed, "feed-fast"}} {
		files[tc.projectPath+"/"+change+"/tasks.md"] = "## 1. Работа\n- [x] Сделано\n\n## Review\n- [ ] R1 Проверка\n"
		files[tc.projectPath+"/"+change+"/proposal.md"] = "## Mode\n\ninteractive\n"
		files[tc.projectPath+"/sdd.yaml"] = "checks:\n  fast:\n    - {name: " + tc.check + ", run: 'pwd -P'}\n"
	}
	main := vcstest.Init(t, files)
	messagesRoot, feedRoot := filepath.Join(main, messages), filepath.Join(main, feed)
	baseTree := vcstest.Git(t, main, "rev-parse", "HEAD^{tree}")
	mustRun(t, feedRoot, "check", "fast")
	state := fixtureScopePath(main, messages)
	foreignState := fixtureScopePath(main, feed)
	assert.FileExists(t, filepath.Join(foreignState, "runs", "checks", baseTree, "fast.yaml"))
	memos := t.TempDir()
	bin := t.TempDir()
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
cat >/dev/null
cat inputs/checks.txt > "$SDD_REVIEW_MEMOS/$(basename "$PWD").txt"
test -f project/projects/messages/openspec/changes/search/tasks.md || exit 3
printf '%s\n' '{"status":"complete","summary":"Проверено","covered":[5],"findings":[]}' > result.json
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "pi"), []byte(script), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SDD_REVIEW_MEMOS", memos)

	for _, own := range []bool{false, true} {
		if own {
			mustRun(t, messagesRoot, "gate", "rollback", "search", "review")
			mustRun(t, messagesRoot, "check", "fast")
		}
		out, code := run(t, messagesRoot, "step", "run", "search", "review", "--agent", "pi", "--json")
		require.Equal(t, CodeGatePending, code, out)
		recorded := reviewRunOutput(t, out)
		file := filepath.Join(state, "runs", recorded.ID, "review.yaml")
		var saved review.Record
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NoError(t, yaml.Unmarshal(data, &saved))
		assert.Equal(t, baseTree, saved.Tree)
		assert.NoFileExists(t, filepath.Join(foreignState, "runs", recorded.ID, "review.yaml"))
		for _, direction := range []string{"spec", "code", "tests"} {
			memo := reviewRead(t, memos, direction+".txt")
			assert.NotContains(t, memo, "feed-fast")
			if own {
				assert.Contains(t, memo, "messages-fast")
				assert.Contains(t, memo, baseTree)
			} else {
				assert.Contains(t, memo, "неизвестны")
			}
		}
	}
}

func TestReviewMarksOnlyCoveredTasks(t *testing.T) {
	root := reviewFixture(t)
	const tasks = "openspec/changes/demo/tasks.md"
	withExtra := strings.Replace(reviewRead(t, root, tasks), "R1 Проверка\n", "R1 Проверка\n- [ ] R2 Другая\n", 1)
	vcstest.Commit(t, root, map[string]string{tasks: withExtra})
	result := applyRecord(t, root, CodeGatePending)
	work := reviewWorktree(root)
	after := reviewRead(t, work, "tasks.md")
	assert.Contains(t, after, "- [x] R1 Проверка")
	assert.Contains(t, after, "- [ ] R2 Другая")
	saved, err := os.ReadFile(reviewRecordFile(root, result.ID))
	require.NoError(t, err)
	var reports review.Record
	require.NoError(t, yaml.Unmarshal(saved, &reports))
	assert.Equal(t, 1, reports.Outcomes[1].Report.Findings[0].Line)
	assert.Contains(t, reviewRead(t, work, "review.md"), reports.Tree)
}

func TestAbortPartiallyPublishedReview(t *testing.T) {
	root := reviewFixture(t)
	_, code := run(t, root, "step", "start", "demo", "review")
	require.Equal(t, CodeOK, code)
	work := reviewWorktree(root)
	original := reviewRead(t, work, "review.md")
	vcstest.Write(t, work, map[string]string{"review.md": original + "\n## Частичная запись\n"})
	_, code = run(t, root, "step", "abort", "demo", "review")
	require.Equal(t, CodeOK, code)
	assert.Equal(t, original, reviewRead(t, work, "review.md"))
	assert.Contains(t, reviewRead(t, work, "tasks.md"), "- [ ] R1 Проверка")
}

func TestCancelReviewWaitsForAllProcesses(t *testing.T) {
	root := reviewFixture(t)
	t.Setenv("SDD_TEST_REVIEW_MODE", "wait")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := NewRoot("test")
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"step", "run", "demo", "review", "--root", root, "--agent", "pi", "--json"})
	finished := make(chan error, 1)
	go func() { finished <- cmd.ExecuteContext(ctx) }()
	directions := []string{"spec", "code", "tests"}
	require.Eventually(t, func() bool {
		for _, direction := range directions {
			if _, err := os.Stat(filepath.Join(root, "started-"+direction)); err != nil {
				return false
			}
		}
		return true
	}, 5*time.Second, 20*time.Millisecond)
	cancel()
	err := <-finished
	require.Equal(t, CodeInterrupted, codeOf(err))
	for _, direction := range directions {
		assert.FileExists(t, filepath.Join(root, "stopped-"+direction))
	}
	assert.False(t, reviewRunOutput(t, out.String()).Pending)
}

func reviewRunOutput(t *testing.T, output string) gate.RunRecord {
	t.Helper()
	var doc struct {
		Run struct {
			ID      string `json:"id"`
			Pending bool   `json:"gatePending"`
			Reason  string `json:"reason"`
		} `json:"run"`
	}
	require.NoError(t, json.Unmarshal([]byte(output), &doc))
	return gate.RunRecord{ID: doc.Run.ID, Pending: doc.Run.Pending, Reason: doc.Run.Reason}
}

func reviewWorktree(root string) string {
	dir := filepath.Join(fixtureChangeWorktree(root, "demo"), "openspec", "changes", "demo")
	return dir
}

func reviewRecordFile(root, id string) string {
	file := filepath.Join(fixtureScopePath(root, "."), "runs", id, "review.yaml")
	return file
}

func reviewRead(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	require.NoError(t, err)
	return string(data)
}

func reviewFixture(t *testing.T) string {
	t.Helper()
	t.Setenv("SDD_TEST_REVIEW_LOG_DIR", t.TempDir())
	const checks = `checks:
  fast:
    - name: smoke
      run: |
        file=openspec/changes/demo/review.md
        if grep -q 'Предыдущая проверка' "$file"; then
          printf 'repeat\n'
        elif grep -q 'исправлено' source.txt; then
          printf 'fixed\n'
        elif grep -q '## Проверка' "$file"; then
          printf 'review\n'
        else
          printf 'initial\n'
        fi >> "$SDD_TEST_REVIEW_LOG_DIR/fast.log"
`
	root := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n- [x] Работа\n\n## Review\n- [ ] R1 Проверка\n\n" +
			"## Acceptance fixes\n- [ ] F1 Исправить\n- [ ] F2 Re-run review on fixes\n",
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"openspec/changes/demo/review.md":   "# История\n",
		"sdd.yaml":                          checks,
		"source.txt":                        "исходник\n",
	})
	bin := t.TempDir()
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
if [ ! -f inputs/change.diff ]; then
  cat > "$SDD_TEST_REVIEW_ROOT/prompt.txt"
  sed 's/\[ \] F1/[x] F1/' openspec/changes/demo/tasks.md > tasks.next
  mv tasks.next openspec/changes/demo/tasks.md
  printf 'исправлено\n' > source.txt
  exit
fi
cat >/dev/null
if [ "$SDD_TEST_REVIEW_EXPECT_CHECKS" = "yes" ]; then
  grep -q 'smoke' inputs/checks.txt || exit 3
fi
direction=$(basename "$PWD")
if [ "$SDD_TEST_REVIEW_MODE" = "wait" ]; then
  trap 'printf stopped > "$SDD_TEST_REVIEW_ROOT/stopped-$direction"; exit 0' TERM
  printf started > "$SDD_TEST_REVIEW_ROOT/started-$direction"
  while :; do sleep 1; done
fi
if [ "$direction" = "code" ]; then
  case "$SDD_TEST_REVIEW_MODE" in
    broken) printf '{' > result.json; exit ;;
    missing) exit ;;
    bad-link)
      printf '%s\n' '{"status":"complete","summary":"Ошибка","covered":[],"findings":[{"file":"../outside","description":"ошибка","basis":"проверка"}]}' > result.json
      exit ;;
    changed) printf 'изменено\n' > "$SDD_TEST_REVIEW_WORKTREE/source.txt" ;;
    timeout) sleep 10 ;;
  esac
fi
if grep -q 'исправлено' project/source.txt; then
  printf '%s\n' '{"status":"complete","summary":"Исправление проверено","covered":[],"findings":[]}' > result.json
elif [ "$direction" = "code" ]; then
  printf '%s\n' '{"status":"complete","summary":"Проверено","covered":[],"findings":[{"file":"source.txt","line":1,"description":"Исходная находка","basis":"Обоснование"}]}' > result.json
elif [ "$direction" = "spec" ]; then
  printf '%s\n' '{"status":"complete","summary":"Проверено","covered":[5],"findings":[]}' > result.json
else
  printf '%s\n' '{"status":"complete","summary":"Проверено","covered":[],"findings":[]}' > result.json
fi
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "pi"), []byte(script), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SDD_TEST_REVIEW_ROOT", root)
	t.Setenv("SDD_TEST_REVIEW_WORKTREE", fixtureChangeWorktree(root, "demo"))
	t.Setenv("SDD_TEST_REVIEW_MODE", "success")
	return root
}
