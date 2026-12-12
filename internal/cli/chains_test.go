package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/chains"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

type chainResult struct {
	ID      string          `json:"id"`
	Address string          `json:"address"`
	State   string          `json:"state"`
	Head    string          `json:"head"`
	Current json.RawMessage `json:"current"`
	Reason  json.RawMessage `json:"reason"`
	Code    int             `json:"code"`
	Links   []struct {
		Change   string          `json:"change"`
		Attempt  int             `json:"attempt"`
		Commit   json.RawMessage `json:"commit"`
		Decision json.RawMessage `json:"decision"`
	} `json:"links"`
}

func chainJSON(t *testing.T, root, stdout string) []chainResult {
	t.Helper()
	var doc struct {
		Schema int           `json:"schema"`
		Root   string        `json:"root"`
		Chains []chainResult `json:"chains"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.Equal(t, 1, doc.Schema)
	assert.Equal(t, root, doc.Root)
	return doc.Chains
}

func TestChainStopsAndResumesFromTheSavedLink(t *testing.T) {
	root, hold := chainCLIProject(t)
	out, code, err := exec(t, "chain", "run", "mail/search", "--agent", "pi", "--json", "--root", root)
	require.Equal(t, 21, code, "%v\n%s", err, out)
	got := chainJSON(t, root, out)
	require.Len(t, got, 1)
	first := got[0]
	require.Len(t, first.Links, 3)
	assert.Equal(t, "blocked", first.State)
	assert.JSONEq(t, `"ui"`, string(first.Current))
	assert.NotEqual(t, "null", string(first.Links[0].Commit))
	assert.JSONEq(t, "null", string(first.Links[1].Commit))
	assert.JSONEq(t, "null", string(first.Links[2].Commit))
	assert.NoFileExists(t, filepath.Join(root, "index.txt"))

	require.NoError(t, os.Remove(hold))
	out, code, err = exec(t, "resume", first.ID, "--json", "--root", root)
	require.Equal(t, 16, code, "%v\n%s", err, out)
	second := chainJSON(t, root, out)[0]
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, "pending", second.State)
	assert.JSONEq(t, "null", string(second.Current))
	assert.Equal(t, first.Links[0].Commit, second.Links[0].Commit)
	assert.NotEqual(t, "null", string(second.Links[2].Commit))

	shown := mustRun(t, root, "run", "show", first.ID, "--json")
	assert.JSONEq(t, out, shown)
	for _, name := range []string{"index", "ui", "send"} {
		result := mustRun(t, root, "chain", "accept", first.ID, name, "--json")
		state := chainJSON(t, root, result)[0]
		if name == "send" {
			assert.Equal(t, "complete", state.State)
			assert.Contains(
				t,
				readFile(t, onlyChainWorktree(t, root), "features/mail/chains/search.md"),
				"Claim: done "+first.ID,
			)
		}
	}
	rolled := mustRun(t, root, "chain", "rollback", first.ID, "ui", "--json")
	state := chainJSON(t, root, rolled)[0]
	assert.JSONEq(t, `"accepted"`, string(state.Links[0].Decision))
	assert.JSONEq(t, "null", string(state.Links[1].Commit))
	assert.JSONEq(t, "null", string(state.Links[2].Commit))
	assert.Equal(t, 2, state.Links[1].Attempt)
	assert.Equal(t, 2, state.Links[2].Attempt)
	repo, err := vcs.Open(t.Context(), root)
	require.NoError(t, err)
	for _, name := range []string{"ui.txt", "send.txt"} {
		_, readErr := repo.ReadRegular(t.Context(), state.Head, name)
		require.ErrorIs(t, readErr, fs.ErrNotExist)
	}
	preserved, err := repo.IsAncestor(t.Context(), second.Head, state.Head)
	require.NoError(t, err)
	assert.True(t, preserved)
	plan, err := repo.ReadRegular(t.Context(), state.Head, "features/mail/chains/search.md")
	require.NoError(t, err)
	assert.Contains(t, string(plan), " ui 1 rolled-back ")
	assert.Contains(t, string(plan), " send 1 rolled-back ")
	index, err := repo.ReadRegular(t.Context(), state.Head, "index.txt")
	require.NoError(t, err)
	assert.Equal(t, "index\n", string(index))
	worktree := onlyChainWorktree(t, root)
	assert.NoFileExists(t, filepath.Join(worktree, "ui.txt"))
	assert.NoFileExists(t, filepath.Join(worktree, "send.txt"))
	assert.Equal(t, "index\n", readFile(t, worktree, "index.txt"))
	assert.Empty(t, vcstest.Git(t, root, "status", "--porcelain"))

	out, code, err = exec(t, "resume", first.ID, "--json", "--root", root)
	require.Equal(t, 16, code, "%v\n%s", err, out)
	restarted := chainJSON(t, root, out)[0]
	assert.Equal(t, first.Links[0].Commit, restarted.Links[0].Commit)
	assert.NotEqual(t, "null", string(restarted.Links[2].Commit))
}

func TestChainResumesAfterFastChecks(t *testing.T) {
	root, hold := chainCLIProject(t)
	attempts := filepath.Join(t.TempDir(), "attempts")
	t.Setenv("SDD_CHAIN_TEST_UI_LOG", attempts)
	vcstest.Commit(t, root, map[string]string{"sdd.yaml": "checks:\n  fast:\n" +
		"    - name: smoke\n      run: 'test ! -f ui.txt || test ! -f \"$SDD_CHAIN_TEST_HOLD\"'\n" +
		"  full:\n    - name: all\n      run: 'true'\n"})
	out, code, err := exec(t, "chain", "run", "mail/search", "--agent", "pi", "--json", "--root", root)
	require.Equal(t, chains.CodeBlocked, code, "%v\n%s", err, out)
	blocked := chainJSON(t, root, out)[0]
	assert.JSONEq(t, `"ui"`, string(blocked.Current))
	assert.Contains(t, string(blocked.Reason), "готовность")
	repo, err := vcs.Open(t.Context(), root)
	require.NoError(t, err)
	plan, err := repo.ReadRegular(t.Context(), blocked.Head, "features/mail/chains/search.md")
	require.NoError(t, err)
	assert.Contains(t, string(plan), "Block: fast-or-artifacts ui")
	assert.Equal(t, 1, strings.Count(string(plan), " ui 1 blocked none"))
	assert.Equal(t, "ui\nui\n", readFile(t, filepath.Dir(attempts), filepath.Base(attempts)))

	worktree := onlyChainWorktree(t, root)
	task := "openspec/changes/ui/tasks.md"
	marked := readFile(t, worktree, task)
	require.NoError(t, os.Remove(filepath.Join(worktree, "ui.txt")))
	out, code, err = exec(t, "resume", blocked.ID, "--json", "--root", root)
	require.Equal(t, chains.CodeBlocked, code, "%v\n%s", err, out)
	assert.Contains(t, string(chainJSON(t, root, out)[0].Reason), "расходится")
	assert.Equal(t, marked, readFile(t, worktree, task))
	assert.NoFileExists(t, filepath.Join(worktree, "ui.txt"))

	vcstest.Write(t, worktree, map[string]string{"ui.txt": "ui\n"})
	require.NoError(t, os.Remove(hold))
	out, code, err = exec(t, "resume", blocked.ID, "--json", "--root", root)
	require.Equal(t, chains.CodePending, code, "%v\n%s", err, out)
	ready := chainJSON(t, root, out)[0]
	assert.Equal(t, "pending", ready.State)
	assert.JSONEq(t, "null", string(ready.Reason))
	assert.Equal(t, blocked.Links[0].Commit, ready.Links[0].Commit)
	assert.NotEqual(t, "null", string(ready.Links[2].Commit))
}

func TestChainRejectsFullChecksThatChangeTheTree(t *testing.T) {
	root, _ := chainCLIProject(t)
	vcstest.Commit(t, root, map[string]string{"sdd.yaml": "checks:\n  fast:\n" +
		"    - name: smoke\n      run: 'true'\n" +
		"  full:\n    - name: all\n      run: 'test ! -f ui.txt || touch changed-by-checks.txt'\n"})
	out, code, err := exec(t, "chain", "run", "mail/search", "--agent", "pi", "--json", "--root", root)
	require.Equal(t, chains.CodeBlocked, code, "%v\n%s", err, out)
	blocked := chainJSON(t, root, out)[0]
	assert.JSONEq(t, "null", string(blocked.Links[1].Commit))
	assert.JSONEq(t, "null", string(blocked.Links[2].Commit))
	assert.Contains(t, string(blocked.Reason), "полные проверки")
	assert.FileExists(t, filepath.Join(onlyChainWorktree(t, root), "changed-by-checks.txt"))
}

func onlyChainWorktree(t *testing.T, root string) string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(fixtureScopePath(root, "."), "wt", ".chain-*"))
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	return dirs[0]
}

func TestChainRunsIndependentCopiesInParallel(t *testing.T) {
	root, _ := chainCLIProject(t)
	registryPath := "features/mail/tasks.md"
	registry := readFile(t, root, registryPath)
	tasks := readFile(t, root, "openspec/changes/index/tasks.md")
	plan := "# Проверка\n\nBase: main\nClaim: free\nBlock: none\n\n## Links\n\n" +
		"- audit - Проверить архив.\n\n## Log\n"
	vcstest.Commit(t, root, map[string]string{
		registryPath:                         registry + "- [ ] audit - Архив deps: none\n",
		"features/mail/chains/audit.md":      plan,
		"openspec/changes/audit/tasks.md":    tasks,
		"openspec/changes/audit/proposal.md": "## Mode\n\nautonomous\n",
	})
	t.Setenv("SDD_CHAIN_TEST_PEERS", t.TempDir())
	out, code, err := exec(t, "chain", "run", "mail/search", "mail/audit", "--agent", "pi", "--json", "--root", root)
	require.Equal(t, 21, code, "%v\n%s", err, out)
	records := chainJSON(t, root, out)
	require.Len(t, records, 2)
	assert.Equal(t, "mail/search", records[0].Address)
	assert.Equal(t, "blocked", records[0].State)
	assert.Equal(t, "mail/audit", records[1].Address)
	assert.Equal(t, "pending", records[1].State)
	assert.NotEqual(t, records[0].ID, records[1].ID)

	dirs := vcstest.Git(t, root, "worktree", "list", "--porcelain")
	prefix := filepath.Join(fixtureScopePath("", "."), "wt", ".chain-")
	assert.Equal(t, 2, strings.Count(dirs, prefix))
	assert.Empty(t, vcstest.Git(t, root, "status", "--porcelain"))
}

func TestChainUsageAndSchema(t *testing.T) {
	root, _ := chainCLIProject(t)
	cases := []struct {
		args []string
		code int
	}{
		{[]string{"chain", "run", "mail/missing", "--agent", "pi"}, CodeNotFound},
		{[]string{"chain", "run", "../wrong", "--agent", "pi"}, CodeUsage},
		{[]string{"resume", "absent"}, CodeNotFound},
		{[]string{"chain", "run", "mail/search", "mail/search", "--agent", "pi"}, CodePreflight},
	}
	for _, tc := range cases {
		_, code := run(t, root, tc.args...)
		assert.Equal(t, tc.code, code, "%v", tc.args)
	}
	assert.NoDirExists(t, filepath.Join(root, ".sdd"))
	out, code, err := exec(t, "version", "--json")
	require.NoError(t, err)
	require.Equal(t, CodeOK, code)
	var versions map[string]int
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(out), &fields))
	delete(fields, "version")
	remaining, err := json.Marshal(fields)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(remaining, &versions))
	assert.Equal(t, 1, versions["runSchema"])
	assert.Equal(t, 1, versions["featureSchema"])
	assert.Equal(t, 1, versions["chainSchema"])
}

func TestChainReportsUnreadableFilesOnBase(t *testing.T) {
	for _, name := range []string{"features/mail/context.md", "openspec/changes/ui/tasks.md"} {
		t.Run(name, func(t *testing.T) {
			root, _ := chainCLIProject(t)
			file := filepath.Join(root, name)
			valid := readFile(t, root, name)
			require.NoError(t, os.Remove(file))
			require.NoError(t, os.Symlink("proposal.md", file))
			vcstest.Commit(t, root, nil)
			require.NoError(t, os.Remove(file))
			vcstest.Write(t, root, map[string]string{name: valid})
			out, code, err := exec(t, "chain", "run", "mail/search", "--agent", "pi", "--root", root)
			assert.Equal(t, CodeReadError, code, "%v\n%s", err, out)
			require.ErrorContains(t, err, name)
			assert.NoDirExists(t, filepath.Join(root, ".sdd"))
		})
	}
}

func chainCLIProject(t *testing.T) (root, hold string) {
	t.Helper()
	tasks := "## 1. Реализация\n\n- [ ] 1.1 Выполнить.\n\n## Review\n\n- [ ] R1 Проверить.\n"
	plan := "# План\n\nBase: main\nClaim: free\nBlock: none\n\n## Links\n\n" +
		"- index - Подготовить индекс.\n- ui - Подключить поиск.\n- send - Передать результат.\n\n## Log\n"
	files := map[string]string{
		"features/mail/context.md":       "Поиск писем пользователя по теме.\n",
		"features/mail/tasks.md":         "- [ ] index - Индекс deps: none\n- [ ] ui - Поиск deps: index\n- [ ] send - Передача deps: ui\n",
		"features/mail/chains/search.md": plan,
		"sdd.yaml": "checks:\n  fast:\n    - name: smoke\n      run: 'true'\n" +
			"  full:\n    - name: all\n      run: 'test ! -f ui.txt || test ! -f \"$SDD_CHAIN_TEST_HOLD\"'\n",
	}
	for _, name := range []string{"index", "ui", "send"} {
		prefix := "openspec/changes/" + name + "/"
		files[prefix+"tasks.md"] = tasks
		files[prefix+"proposal.md"] = "## Mode\n\nautonomous\n"
	}
	root = vcstest.Init(t, files)
	hold = filepath.Join(t.TempDir(), "hold")
	require.NoError(t, os.WriteFile(hold, []byte("wait\n"), 0o600))
	t.Setenv("SDD_CHAIN_TEST_HOLD", hold)
	writeChainPi(t)
	return root, hold
}

func writeChainPi(t *testing.T) {
	t.Helper()
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
if [ -f inputs/change.diff ]; then
  cat >/dev/null
  printf '%s\n' '{"status":"complete","summary":"Проверено","covered":[7],"findings":[]}' > result.json
  exit
fi
prompt=$(cat)
mode_checked=
for file do
  case "$file" in
    */sdd-pi-*.ts) grep -q -- '--run' "$file" || exit 11; mode_checked=yes ;;
  esac
done
test "$mode_checked" = yes || exit 11
name=$(printf '%s\n' "$prompt" | sed -n '1s/^Изменение "\([^"]*\)".*/\1/p')
case "$name" in
  index|audit) ;;
  ui)
    if [ -n "$SDD_CHAIN_TEST_UI_LOG" ]; then printf '%s\n' "$name" >> "$SDD_CHAIN_TEST_UI_LOG"; fi
    file=openspec/changes/index/report.md
    printf '%s\n' "$prompt" | grep -Fq "$file" &&
      grep -Fq 'Условие передачи результата — Подготовить индекс.' "$file" &&
      grep -Fq '## Review — accepted' "$file" &&
      test -f index.txt || exit 12 ;;
  send)
    file=openspec/changes/ui/report.md
    printf '%s\n' "$prompt" | grep -Fq "$file" &&
      grep -Fq 'Условие передачи результата — Подключить поиск.' "$file" &&
      test -f ui.txt || exit 13 ;;
  *) exit 14 ;;
esac
if [ -n "$SDD_CHAIN_TEST_PEERS" ]; then
  partner=""
  case "$name" in
    index) partner=audit ;;
    audit) partner=index ;;
  esac
  if [ -n "$partner" ]; then
    : > "$SDD_CHAIN_TEST_PEERS/$name"
    i=0
    until [ -f "$SDD_CHAIN_TEST_PEERS/$partner" ]; do
      i=$((i+1))
      [ "$i" -lt 200 ] || exit 15
      sleep 0.05
    done
  fi
fi
tasks="openspec/changes/$name/tasks.md"
sed 's/\[ \] 1\.1/[x] 1.1/' "$tasks" > tasks.next
mv tasks.next "$tasks"
printf '%s\n' "$name" > "$name.txt"
`
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "pi"), []byte(script), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
