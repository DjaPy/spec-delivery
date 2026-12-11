package cli

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/cliout"
)

func TestLintFindingsAndExitCodes(t *testing.T) {
	changeName := "demo"
	cleanTasks := "## 1. Каркас\n\n- [x] 1.1 сделано\n\n## Review\n\n- [x] R1 ревью\n"
	warningTasks := cleanTasks + "\n## Manual\n"
	errorTasks := "## 1. Каркас\n\n- [ ] 1.1 не сделано\n"

	cases := []struct {
		name     string
		tasks    string
		args     []string
		wantCode int
		wantOut  []string
		wantErr  []string
	}{
		{
			name:     "форма в порядке",
			tasks:    cleanTasks,
			wantCode: CodeOK,
			wantOut:  []string{"находок нет"},
		},
		{
			name:     "предупреждение не меняет код выхода",
			tasks:    warningTasks,
			wantCode: CodeOK,
			wantOut:  []string{"warning empty-section"},
		},
		{
			name:     "предупреждение в строгом режиме становится ошибкой",
			tasks:    warningTasks,
			args:     []string{"--strict"},
			wantCode: CodeLint,
			wantOut:  []string{"error empty-section"},
		},
		{
			name:     "сломанная форма",
			tasks:    errorTasks,
			wantCode: CodeLint,
			wantOut:  []string{"error review-missing"},
		},
		{
			name:     "имя change'а в аргументе",
			tasks:    errorTasks,
			args:     []string{changeName},
			wantCode: CodeLint,
			wantOut:  []string{"error review-missing"},
		},
		{
			name:     "неизвестное имя change'а",
			tasks:    cleanTasks,
			args:     []string{"missing"},
			wantCode: CodeNotFound,
			wantErr:  []string{"missing", changeName},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := fixture(t, map[string]string{changeName: c.tasks})

			out, code, err := exec(t, append([]string{"lint", "--root", root}, c.args...)...)

			assert.Equal(t, c.wantCode, code)
			for _, fragment := range c.wantOut {
				assert.Contains(t, out, fragment)
			}
			for _, fragment := range c.wantErr {
				assert.ErrorContains(t, err, fragment)
			}
		})
	}
}

func TestLintLineFormat(t *testing.T) {
	changeName := "demo"
	unknownHeading := "## Questions from review"
	lines := []string{"## 1. Каркас", "", "- [ ] 1.1 сделать", "", unknownHeading, "", "- [ ] Q1 вопрос", ""}
	tasks := strings.Join(lines, "\n")
	tasksFile := path.Join("openspec", "changes", changeName, "tasks.md")
	headingLine := strconv.Itoa(slices.Index(lines, unknownHeading) + 1)

	root := fixture(t, map[string]string{changeName: tasks})
	out, code, _ := exec(t, "lint", "--root", root)

	assert.Equal(t, CodeLint, code)
	assert.Equal(t, []string{
		tasksFile + ": error review-missing — нет раздела ## Review",
		tasksFile + ":" + headingLine +
			`: error unknown-section — заголовок "Questions from review" не из словаря разделов`,
	}, strings.Split(strings.TrimSpace(out), "\n"))
}

func TestLintJSONContract(t *testing.T) {
	changeName := "demo"
	cleanTasks := "## 1. Каркас\n\n- [x] 1.1 сделано\n\n## Review\n\n- [x] R1 ревью\n"
	warningTasks := cleanTasks + "\n## Manual\n"

	t.Run("чистый проект даёт пустой массив", func(t *testing.T) {
		root := fixture(t, map[string]string{changeName: cleanTasks})

		out, code, _ := exec(t, "lint", "--root", root, "--json")

		var doc struct {
			Schema   int              `json:"schema"`
			Root     string           `json:"root"`
			Findings []map[string]any `json:"findings"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &doc))
		assert.Equal(t, CodeOK, code)
		assert.Equal(t, cliout.LintSchema, doc.Schema)
		assert.NotNil(t, doc.Findings)
		assert.Empty(t, doc.Findings)
		assert.Contains(t, out, `"findings": []`)
	})

	t.Run("строгий режим меняет только уровни", func(t *testing.T) {
		root := fixture(t, map[string]string{changeName: warningTasks})

		plain, plainCode, _ := exec(t, "lint", "--root", root, "--json")
		strict, strictCode, _ := exec(t, "lint", "--root", root, "--json", "--strict")

		plainFindings := findings(t, plain)
		strictFindings := findings(t, strict)

		require.NotEmpty(t, plainFindings)
		require.Len(t, strictFindings, len(plainFindings))
		assert.Equal(t, CodeOK, plainCode)
		assert.Equal(t, CodeLint, strictCode)

		for i, f := range plainFindings {
			assert.Equal(t, f["rule"], strictFindings[i]["rule"])
			assert.Equal(t, f["line"], strictFindings[i]["line"])
			assert.Equal(t, f["message"], strictFindings[i]["message"])
			assert.Equal(t, "error", strictFindings[i]["level"])
		}
	})
}

func findings(t *testing.T, out string) []map[string]any {
	t.Helper()
	var doc struct {
		Findings []map[string]any `json:"findings"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	return doc.Findings
}

type lintRun struct {
	out  string
	code int
}

func TestLintBrokenArtifactDoesNotStopTheRun(t *testing.T) {
	broken := "broken"
	readable := "readable"
	tasks := "## 1. Каркас\n\n- [x] 1.1 сделано\n\n## Review\n\n- [x] R1 ревью\n"
	withoutReview := "## 1. Каркас\n\n- [ ] 1.1 сделать\n"
	limit := 10 * time.Second

	cases := []struct {
		name    string
		file    string
		useMode bool
		replace func(t *testing.T, file string)
		reason  string
	}{
		{
			name:    "нет прав на чтение",
			file:    "tasks.md",
			useMode: true,
			replace: func(t *testing.T, file string) {
				require.NoError(t, os.Chmod(file, 0o000))
				t.Cleanup(func() { _ = os.Chmod(file, 0o600) })
			},
			reason: "нет прав на чтение",
		},
		{
			name: "каталог вместо файла",
			file: "proposal.md",
			replace: func(t *testing.T, file string) {
				require.NoError(t, os.Remove(file))
				require.NoError(t, os.Mkdir(file, 0o755))
			},
			reason: "не обычный файл",
		},
		{
			name: "именованный канал вместо файла",
			file: "tasks.md",
			replace: func(t *testing.T, file string) {
				require.NoError(t, os.Remove(file))
				require.NoError(t, syscall.Mkfifo(file, 0o600))
			},
			reason: "не обычный файл",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.useMode && os.Geteuid() == 0 {
				t.Skip("под root права доступа не ограничивают чтение")
			}
			root := fixture(t, map[string]string{broken: tasks, readable: withoutReview})
			c.replace(t, filepath.Join(root, "openspec", "changes", broken, c.file))

			done := make(chan lintRun, 1)
			go func() {
				out, code, _ := exec(t, "lint", "--root", root)
				done <- lintRun{out: out, code: code}
			}()

			var run lintRun
			select {
			case run = <-done:
			case <-time.After(limit):
				require.FailNow(t, "lint повис на артефакте", c.name)
			}

			assert.Equal(t, CodeReadError, run.code)
			assert.Equal(t, []string{
				"openspec/changes/broken/" + c.file + ": error unreadable — артефакт не читается: " + c.reason,
				"openspec/changes/readable/tasks.md: error review-missing — нет раздела ## Review",
			}, strings.Split(strings.TrimSpace(run.out), "\n"))
		})
	}
}

func TestChangesDirReadErrorInProjectLanguage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("под root права доступа не ограничивают чтение")
	}
	want := "openspec/changes: нет прав на чтение"

	for _, command := range []string{"status", "lint"} {
		t.Run(command, func(t *testing.T) {
			root := fixture(t, map[string]string{"demo": "## 1. Каркас\n"})
			changes := filepath.Join(root, "openspec", "changes")
			require.NoError(t, os.Chmod(changes, 0o000))
			t.Cleanup(func() { _ = os.Chmod(changes, 0o755) })

			_, code, err := exec(t, command, "--root", root)

			assert.Equal(t, CodeReadError, code)
			require.Error(t, err)
			assert.Equal(t, want, err.Error())
		})
	}
}

func TestLintDoesNotFollowSymlinkOutOfRoot(t *testing.T) {
	changeName := "outside"
	tasks := "## 1. Каркас\n\n- [x] 1.1 секрет снаружи\n\n## Review\n\n- [x] R1 ревью\n"

	root := fixture(t, map[string]string{"demo": tasks})
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "tasks.md"), []byte(tasks), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "openspec", "changes", changeName)))

	out, code, _ := exec(t, "lint", "--root", root)

	assert.Equal(t, CodeReadError, code)
	assert.Equal(t, []string{
		"openspec/changes/outside/proposal.md: error unreadable — артефакт не читается: путь уходит за пределы корня проекта",
		"openspec/changes/outside/tasks.md: error unreadable — артефакт не читается: путь уходит за пределы корня проекта",
	}, strings.Split(strings.TrimSpace(out), "\n"))
}

func TestCommentedTaskIsInvisibleToStatusAndLint(t *testing.T) {
	tasks := "## 1. Каркас\n\n- [x] 1.1 сделано\n\n" +
		"<!--\n## 2. Шаблон\n\n- [ ] 2.1 скрытая задача\n-->\n\n" +
		"## Review\n\n- [x] R1 ревью\n"
	root := fixture(t, map[string]string{"demo": tasks})

	statusOut, code, _ := exec(t, "status", "demo", "--root", root)
	require.Equal(t, CodeOK, code)
	assert.Contains(t, statusOut, "работа агента:  закрыта (2)")
	assert.NotContains(t, statusOut, "Шаблон")

	lintOut, code, _ := exec(t, "lint", "demo", "--root", root, "--strict")
	assert.Equal(t, CodeOK, code)
	assert.NotContains(t, lintOut, "demo/tasks.md")
}
