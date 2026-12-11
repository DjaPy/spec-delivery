package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestApplyStopsForEachAcceptance(t *testing.T) {
	root := applyFixture(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "pi")
	prompt := filepath.Join(dir, "prompt")
	full := filepath.Join(dir, "full")
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
if [ "$SDD_TEST_NEXT" = "review" ]; then
  cat >/dev/null
  printf '%s\n' '{"status":"complete","summary":"Готово","covered":[5],"findings":[]}' > result.json
  exit
fi
cat > "$SDD_TEST_PROMPT"
case "$SDD_TEST_NEXT" in
  1) sed 's/\[ \] Работа/[x] Работа/' openspec/changes/demo/tasks.md > tasks.next ;;
  *) exit 2 ;;
esac
mv tasks.next openspec/changes/demo/tasks.md
printf '%s\n' "$SDD_TEST_NEXT" >> output.txt
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SDD_TEST_PROMPT", prompt)
	t.Setenv("SDD_TEST_FULL", full)
	t.Setenv("SDD_TEST_NEXT", "1")
	first := applyRecord(t, root, CodeGatePending)
	require.Equal(t, "1", first.Step)
	assert.Equal(t, gate.RunPending, first.State)
	_, code := run(t, root, "apply", "demo", "--agent", "pi", "--json")
	assert.Equal(t, CodeGatePending, code)
	_, code = run(t, root, "gate", "comment", "demo", "1", "output.txt:1", "Уточнить результат")
	require.Equal(t, CodeOK, code)
	_, code = run(t, root, "gate", "refine", "code", "demo", "1")
	require.Equal(t, CodeOK, code)
	refined := applyRecord(t, root, CodeGatePending)
	require.Equal(t, "1", refined.Step)
	assert.Equal(t, 2, refined.Attempt)
	assert.NotEmpty(t, first.Post)
	assert.Equal(t, first.Post, previousSnapshot(t, root))
	text, err := os.ReadFile(prompt)
	require.NoError(t, err)
	for _, want := range []string{"Уточнить результат", "попытка 1", "Прежние проверки, исход passed"} {
		assert.Contains(t, string(text), want)
	}
	_, code = run(t, root, "gate", "accept", "demo", "1")
	require.Equal(t, CodeOK, code)
	t.Setenv("SDD_TEST_NEXT", "review")
	second := applyRecord(t, root, CodeGatePending)
	require.Equal(t, "review", second.Step)
	_, code = run(t, root, "gate", "accept", "demo", "review")
	require.Equal(t, CodeOK, code)
	require.NoError(t, os.Remove(bin))
	final := applyRecord(t, root, CodeOK)
	require.Equal(t, gate.RunComplete, final.State)
	require.NotNil(t, final.Full)
	assert.Equal(t, "passed", final.Full.State)
	again := applyRecord(t, root, CodeOK)
	require.NotNil(t, again.Full)
	assert.Equal(t, final.Full.Tree, again.Full.Tree)
	count, err := os.ReadFile(full)
	require.NoError(t, err)
	assert.Equal(t, "x", string(count))
	wtTasks := filepath.Join(root, ".sdd", "wt", "demo", "openspec", "changes", "demo", "tasks.md")
	tasks, err := os.ReadFile(wtTasks)
	require.NoError(t, err)
	assert.Contains(t, string(tasks), "- [ ] Решение человека")
}

func TestApplyFullFailures(t *testing.T) {
	for _, tt := range []struct {
		name, command string
		code          int
		want          string
	}{
		{"неуспех", "false", CodeChecks, "failed"},
		{"изменение дерева", "touch неожиданный-файл", CodeChecks, "invalid"},
		{"нет набора", "", CodePreflight, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{
				"openspec/changes/demo/tasks.md":    "## 1. Шаг\n- [x] Работа\n\n## Review\n- [x] Проверка\n",
				"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
			}
			if tt.command != "" {
				files["sdd.yaml"] = "checks:\n  full:\n    - { name: final, run: '" + tt.command + "' }\n"
			}
			root := vcstest.Init(t, files)
			if tt.want == "" {
				_, code := run(t, root, "apply", "demo", "--agent", "pi", "--json")
				require.Equal(t, tt.code, code)
				assert.NoDirExists(t, filepath.Join(root, ".sdd", "wt", "demo"))
				return
			}
			record := applyRecord(t, root, tt.code)
			require.NotNil(t, record.Full)
			assert.Equal(t, tt.want, record.Full.State)
		})
	}
}

func TestApplyIndependentReviewAndFlags(t *testing.T) {
	root := gitProject(t, "## 1. Шаг\n- [x] Работа\n\n## Review\n- [ ] Провести ревью по трём фокусам\n")
	for _, args := range [][]string{nil, {"--agent", "unknown"}, {"--agent", "pi", "--timeout", "0s"}} {
		full := append([]string{"apply", "demo"}, args...)
		_, code := run(t, root, full...)
		require.Equal(t, CodeUsage, code)
	}
	_, code := run(t, root, "apply", "demo", "--agent", "pi", "--json")
	require.Equal(t, CodePreflight, code)
	assert.NoDirExists(t, filepath.Join(root, ".sdd", "wt", "demo"))
}

func TestReviewPreflightNamesUnavailableDirection(t *testing.T) {
	root := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md":    "## 1. Шаг\n- [x] Работа\n\n## Review\n- [ ] Проверка\n",
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"sdd.yaml": "checks: {fast: [{name: smoke, run: 'true'}]}\n" +
			"review: {code: {agent: omp}}\n",
	})
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "pi"), []byte("#!/bin/sh\nprintf '0.84.2\\n'\n"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "omp"), []byte("#!/bin/sh\nexit 1\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, args := range [][]string{{"apply", "demo"}, {"step", "run", "demo", "review"}} {
		args = append(args, "--agent", "pi", "--root", root)
		_, code, err := exec(t, args...)
		require.Equal(t, CodePreflight, code)
		require.ErrorContains(t, err, "code (omp)")
		assert.NoDirExists(t, filepath.Join(root, ".sdd", "wt", "demo"))
	}
}

type applyOutput struct {
	ID      string        `json:"id"`
	Step    string        `json:"step"`
	State   gate.RunState `json:"state"`
	Attempt int           `json:"attempt"`
	Post    string        `json:"post"`
	Full    *applyCheck   `json:"-"`
}

type applyCheck struct {
	State string `json:"state"`
	Tree  string `json:"tree"`
}

func applyRecord(t *testing.T, root string, want int) applyOutput {
	t.Helper()
	out, code := run(t, root, "apply", "demo", "--agent", "pi", "--json")
	require.Equal(t, want, code, out)
	var doc struct {
		Run struct {
			applyOutput
			Checks struct {
				Full *applyCheck `json:"full"`
			} `json:"checks"`
		} `json:"run"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	record := doc.Run.applyOutput
	record.Full = doc.Run.Checks.Full
	return record
}

func applyFixture(t *testing.T) string {
	t.Helper()
	dir := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md":    "## 1. Шаг\n- [ ] Работа\n\n## Review\n- [ ] Проверка\n\n## Acceptance\n- [ ] Решение человека\n",
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"sdd.yaml": "checks:\n  fast:\n    - { name: smoke, run: 'true' }\n" +
			"  full:\n    - name: final\n" +
			"      run: 'test -s openspec/changes/demo/report.md && printf x >> \"$SDD_TEST_FULL\"'\n",
	})
	return dir
}

func previousSnapshot(t *testing.T, root string) string {
	t.Helper()
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	view, err := ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.Len(t, view.Gate.Attempts, 2)
	return view.Gate.Attempts[0].Post
}
