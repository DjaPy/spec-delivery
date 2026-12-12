package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/cliout"
)

const (
	readyTasks = "## 1. Impl\n\n- [x] сделано\n- [x] и это\n\n## Review\n\n- [x] ревью\n\n" +
		"## Open questions\n\n- [ ] вопрос человеку\n"
	openTasks = "## 1. Impl\n\n- [ ] не сделано\n\n## Review\n\n- [ ] ревью\n"
)

func fixture(t *testing.T, changes map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, tasks := range changes {
		dir := filepath.Join(root, "openspec", "changes", name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks.md"), []byte(tasks), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "proposal.md"),
			[]byte("## Mode\n\ninteractive\n"), 0o600))
	}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "openspec", "changes", "archive"), 0o755))
	return root
}

func exec(t *testing.T, args ...string) (stdout string, code int, err error) {
	t.Helper()
	var out bytes.Buffer

	cmd := NewRoot("test")
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)

	err = cmd.Execute()
	return out.String(), codeOf(err), err
}

func codeOf(err error) int {
	if err == nil {
		return CodeOK
	}
	var exit ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	return CodeUsage
}

func TestStatusListsActiveChanges(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks, "beta": openTasks})

	stdout, code, _ := exec(t, "status", "--root", root)
	require.Equal(t, CodeOK, code)

	assert.Contains(t, stdout, "alpha")
	assert.Contains(t, stdout, "beta")
	assert.NotContains(t, stdout, "archive")
}

func TestStatusFindsRootFromSubdirectory(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks})
	sub := filepath.Join(root, "internal", "deep")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	t.Chdir(sub)

	stdout, code, _ := exec(t, "status")
	require.Equal(t, CodeOK, code)
	assert.Contains(t, stdout, "alpha")
}

func TestStatusWithoutRoot(t *testing.T) {
	t.Chdir(t.TempDir())

	_, code, _ := exec(t, "status")
	assert.Equal(t, CodeNoRoot, code)
}

func TestStatusUnknownChange(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks})

	_, code, err := exec(t, "status", "missing", "--root", root)
	assert.Equal(t, CodeNotFound, code)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "alpha", "в ошибке перечислены существующие имена")
}

func TestRootFlagDoesNotSearchUpwards(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks})
	sub := filepath.Join(root, "internal", "deep")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	_, code, err := exec(t, "status", "--root", sub)
	assert.Equal(t, CodeNoRoot, code)
	require.Error(t, err)
	assert.Contains(t, err.Error(), sub)
}

func TestStatusReadErrorsInProjectLanguage(t *testing.T) {
	secret := "## 1. Impl\n\n- [x] секрет снаружи\n\n## Review\n\n- [x] ревью\n"

	cases := []struct {
		name    string
		useMode bool
		prepare func(t *testing.T, root string) string
		reason  string
	}{
		{
			name:    "нет прав на tasks.md",
			useMode: true,
			prepare: func(t *testing.T, root string) string {
				tasks := filepath.Join(root, "openspec", "changes", "alpha", "tasks.md")
				require.NoError(t, os.Chmod(tasks, 0o000))
				t.Cleanup(func() { _ = os.Chmod(tasks, 0o600) })
				return "openspec/changes/alpha/tasks.md"
			},
			reason: "нет прав на чтение",
		},
		{
			name: "change — симлинк за корень",
			prepare: func(t *testing.T, root string) string {
				outside := t.TempDir()
				require.NoError(t, os.WriteFile(filepath.Join(outside, "tasks.md"), []byte(secret), 0o600))
				require.NoError(t, os.Symlink(outside, filepath.Join(root, "openspec", "changes", "outside")))
				return "openspec/changes/outside/tasks.md"
			},
			reason: "путь уходит за пределы корня проекта",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.useMode && os.Geteuid() == 0 {
				t.Skip("под root права доступа не ограничивают чтение")
			}
			root := fixture(t, map[string]string{"alpha": readyTasks})
			file := c.prepare(t, root)

			out, code, err := exec(t, "status", "--root", root)

			assert.Equal(t, CodeReadError, code)
			require.ErrorContains(t, err, file+": "+c.reason)
			assert.NotContains(t, err.Error(), "openat")
			assert.NotContains(t, out, "секрет снаружи")
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("вывод недоступен")
}

func TestOutputFailureIsNotAReadError(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks})

	cmd := NewRoot("test")
	cmd.SetOut(failingWriter{})
	cmd.SetErr(failingWriter{})
	cmd.SetArgs([]string{"status", "--root", root})

	assert.Equal(t, CodeIOError, codeOf(cmd.Execute()), "сбой вывода — не нечитаемый артефакт")
}

func TestUnclosedBlockMakesVerdictUnknown(t *testing.T) {
	cases := []struct {
		name   string
		tasks  string
		reason string
	}{
		{
			name:   "блок кода",
			tasks:  "## 1. Impl\n\n- [x] сделано\n\n```\nпример\n\n## Acceptance fixes\n\n- [ ] правка\n",
			reason: "невыводимо: unclosed-fence",
		},
		{
			name:   "комментарий",
			tasks:  "## 1. Impl\n\n- [x] сделано\n\n<!-- черновик\n\n## Acceptance fixes\n\n- [ ] правка\n",
			reason: "невыводимо: unclosed-comment",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := fixture(t, map[string]string{"alpha": c.tasks})

			stdout, code, _ := exec(t, "status", "--root", root)
			require.Equal(t, CodeOK, code)
			assert.Contains(t, stdout, c.reason)
			assert.NotContains(t, stdout, "готов\n", "скрытая открытая задача не делает change готовым")
		})
	}
}

func TestNotReadyChangeIsNotAnError(t *testing.T) {
	root := fixture(t, map[string]string{"beta": openTasks})

	stdout, code, _ := exec(t, "status", "beta", "--root", root)
	assert.Equal(t, CodeOK, code)
	assert.Contains(t, stdout, "не готов")
}

func TestUnknownFlag(t *testing.T) {
	_, code, err := exec(t, "status", "--bogus")
	assert.Equal(t, CodeUsage, code)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
}

func TestHumanOutputSeparatesAgentAndHumanWork(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks})

	stdout, code, _ := exec(t, "status", "--root", root)
	require.Equal(t, CodeOK, code)

	assert.Contains(t, stdout, "работа агента:  закрыта (3)")
	assert.Contains(t, stdout, "работа человека: открыто 1 из 1")
	assert.NotContains(t, stdout, "3/4")
	assert.NotContains(t, stdout, "\x1b[") // No styling when stdout is not a terminal.
}

func TestStatusJSON(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks, "beta": "## Notes\n\n- [ ] чужой раздел\n"})

	stdout, code, _ := exec(t, "status", "--root", root, "--json")
	require.Equal(t, CodeOK, code)

	var doc struct {
		Schema  int    `json:"schema"`
		Root    string `json:"root"`
		Changes []struct {
			Name     string            `json:"name"`
			Ready    json.RawMessage   `json:"ready"`
			Reason   string            `json:"readyReason"`
			Sections []string          `json:"readySections"`
			Details  []json.RawMessage `json:"sections"`
		} `json:"changes"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))

	assert.Equal(t, 1, doc.Schema)
	assert.Equal(t, root, doc.Root)
	require.Len(t, doc.Changes, 2)

	assert.JSONEq(t, "null", string(doc.Changes[0].Ready), "без sdd.yaml закрытая работа не делает change готовым")
	assert.Equal(t, "checks-missing", doc.Changes[0].Reason)
	assert.Empty(t, doc.Changes[0].Details, "разделы отдаются только для одного change'а")

	assert.JSONEq(t, "null", string(doc.Changes[1].Ready), "невыводимая готовность едет как null")
	assert.NotEmpty(t, doc.Changes[1].Reason)
	assert.Equal(t, []string{"Notes"}, doc.Changes[1].Sections)
}

func TestStatusJSONForSingleChangeCarriesSections(t *testing.T) {
	root := fixture(t, map[string]string{"alpha": readyTasks})

	stdout, code, _ := exec(t, "status", "alpha", "--root", root, "--json")
	require.Equal(t, CodeOK, code)

	var doc struct {
		Changes []struct {
			Sections []struct {
				Heading string `json:"heading"`
				Kind    string `json:"kind"`
				Number  int    `json:"number"`
			} `json:"sections"`
		} `json:"changes"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	require.Len(t, doc.Changes, 1)
	require.Len(t, doc.Changes[0].Sections, 3)
	assert.Equal(t, "1. Impl", doc.Changes[0].Sections[0].Heading)
	assert.Equal(t, "impl", doc.Changes[0].Sections[0].Kind)
	assert.Equal(t, 1, doc.Changes[0].Sections[0].Number)
}

func TestVersion(t *testing.T) {
	statusSchema := 1
	human := fmt.Sprintf("sdd test (схемы: status %d, lint %d, gate %d)",
		cliout.Schema, cliout.LintSchema, cliout.GateSchema)

	stdout, code, _ := exec(t, "version")
	require.Equal(t, CodeOK, code)
	assert.Equal(t, human, strings.TrimSpace(stdout))

	stdout, code, _ = exec(t, "version", "--json")
	require.Equal(t, CodeOK, code)

	var doc struct {
		Version       string `json:"version"`
		StatusSchema  int    `json:"statusSchema"`
		LintSchema    int    `json:"lintSchema"`
		GateSchema    int    `json:"gateSchema"`
		RunSchema     int    `json:"runSchema"`
		FeatureSchema int    `json:"featureSchema"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.Equal(t, "test", doc.Version)
	assert.Equal(t, statusSchema, doc.StatusSchema, "номер схемы status закреплён спекой")
	assert.Equal(t, cliout.Schema, doc.StatusSchema)
	assert.Equal(t, cliout.LintSchema, doc.LintSchema)
	assert.Equal(t, cliout.GateSchema, doc.GateSchema)
	assert.Equal(t, 1, doc.RunSchema)
	assert.Equal(t, 1, doc.FeatureSchema)
}
