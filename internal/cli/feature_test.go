package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

type featureStatusView struct {
	Name          string          `json:"name"`
	Context       string          `json:"context"`
	ContextPath   string          `json:"contextPath"`
	RegistryPath  string          `json:"registryPath"`
	Groomed       json.RawMessage `json:"groomed"`
	GroomedReason string          `json:"groomedReason"`
	Rows          []struct {
		Change        string          `json:"change"`
		Line          int             `json:"line"`
		Done          bool            `json:"done"`
		Dependencies  []string        `json:"dependencies"`
		Source        string          `json:"source"`
		SourcePath    string          `json:"sourcePath"`
		Groomed       json.RawMessage `json:"groomed"`
		GroomedReason string          `json:"groomedReason"`
		ReportPath    string          `json:"reportPath"`
		ReportState   string          `json:"reportState"`
		Report        json.RawMessage `json:"report"`
	} `json:"rows"`
	Issues []struct {
		Path string `json:"path"`
		Line int    `json:"line"`
		Code string `json:"code"`
	} `json:"issues"`
}

func featureStatus(t *testing.T, root string, args ...string) []featureStatusView {
	t.Helper()
	call := slices.Concat([]string{"feature", "status", "--json"}, args)
	out := mustRun(t, root, call...)
	var result struct {
		Schema   int                 `json:"schema"`
		Root     string              `json:"root"`
		Features []featureStatusView `json:"features"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, 1, result.Schema)
	assert.Equal(t, root, result.Root)
	require.NotNil(t, result.Features)
	return result.Features
}

func TestFeatureStatusCollection(t *testing.T) {
	root := fixture(t, map[string]string{"existing": openTasks})
	empty := featureStatus(t, root)
	assert.Empty(t, empty)

	context := "# Поиск\n\nСотрудники ищут письма по теме.\n"
	vcstest.Write(t, root, map[string]string{
		"features/zeta/context.md": context,
		"features/zeta/tasks.md": "- [ ] zeta-ui - Сделать поиск deps: zeta-index, existing\n" +
			"- [ ] zeta-index - Добавить индекс deps: none\n",
		"features/alpha/context.md": context,
	})

	all := featureStatus(t, root)
	require.Len(t, all, 2)
	assert.Equal(t, "alpha", all[0].Name)
	assert.Equal(t, "реестр пуст", all[0].GroomedReason)
	assert.JSONEq(t, "false", string(all[0].Groomed))
	assert.Empty(t, all[0].Rows)
	assert.Equal(t, "zeta", all[1].Name)

	one := featureStatus(t, root, "zeta")
	require.Len(t, one, 1)
	assert.Equal(t, "features/zeta/context.md", one[0].ContextPath)
	assert.Equal(t, "features/zeta/tasks.md", one[0].RegistryPath)
	assert.Equal(t, context, one[0].Context)
	assert.Empty(t, one[0].Issues)
	require.Len(t, one[0].Rows, 2)
	assert.Equal(t, "zeta-ui", one[0].Rows[0].Change)
	assert.Equal(t, 1, one[0].Rows[0].Line)
	assert.Equal(t, []string{"zeta-index", "existing"}, one[0].Rows[0].Dependencies)
	assert.Equal(t, "zeta-index", one[0].Rows[1].Change)

	_, code, err := exec(t, "feature", "status", "absent", "--root", root)
	assert.Equal(t, CodeNotFound, code)
	assert.ErrorContains(t, err, `"absent"`)
}

func TestFeatureGrooming(t *testing.T) {
	cases := []struct {
		name         string
		context      string
		tasks        string
		registry     string
		extraArchive bool
		value        string
		reason       string
		rowValue     string
		source       string
		issue        string
	}{
		{
			name: "с открытыми задачами реализации", tasks: openTasks, value: "true",
			rowValue: "true", source: "active",
		},
		{
			name: "открытый вопрос и закрытая отметка", tasks: readyTasks, value: "false",
			reason: "остались открытые вопросы", rowValue: "false", source: "active",
		},
		{
			name: "предупреждение строгой проверки", tasks: strings.Replace(openTasks, "- [ ]", "* [ ]", 1),
			value: "false", reason: "строгую проверку", rowValue: "false", source: "active",
			issue: "nonstandard-checkbox",
		},
		{
			name: "неоднозначный архив", extraArchive: true, value: "null",
			reason: "несколько архивных постановок", rowValue: "null", source: "ambiguous", issue: "ambiguous-archive",
		},
		{
			name: "активное изменение имеет приоритет", tasks: openTasks, extraArchive: true,
			value: "true", rowValue: "true", source: "active",
		},
		{
			name: "повреждённый реестр", tasks: openTasks, registry: "- [ ] битая запись\n",
			value: "null", reason: "в реестре есть ошибки", rowValue: "true", source: "active", issue: "registry-row",
		},
		{
			name: "в контексте только оформление", tasks: openTasks, context: "# Поиск\n\n---\n\n<p></p>\n",
			value: "false", reason: "нет общей постановки", rowValue: "true", source: "active",
		},
		{
			name: "в контексте только заголовок с подчёркиванием", tasks: openTasks, context: "Поиск\n=====\n",
			value: "false", reason: "нет общей постановки", rowValue: "true", source: "active",
		},
		{
			name: "в контексте только определение ссылки", tasks: openTasks, context: "# Поиск\n\n[docs]: /help\n",
			value: "false", reason: "нет общей постановки", rowValue: "true", source: "active",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			changes := map[string]string{}
			if tt.tasks != "" {
				changes["demo"] = tt.tasks
			}
			root := fixture(t, changes)
			context := "Сотрудники ищут письма по теме.\n"
			if tt.context != "" {
				context = tt.context
			}
			files := map[string]string{
				"features/search/context.md": context,
				"features/search/tasks.md":   "- [x] demo - Сделать поиск deps: none\n" + tt.registry,
			}
			if tt.extraArchive {
				files["openspec/changes/archive/2026-11-24-demo/tasks.md"] = openTasks
				files["openspec/changes/archive/2026-11-25-demo/tasks.md"] = openTasks
			}
			vcstest.Write(t, root, files)
			features := featureStatus(t, root, "search")
			require.Len(t, features, 1)
			f := features[0]
			assert.JSONEq(t, tt.value, string(f.Groomed))
			assert.Contains(t, f.GroomedReason, tt.reason)
			require.Len(t, f.Rows, 1)
			assert.True(t, f.Rows[0].Done)
			assert.JSONEq(t, tt.rowValue, string(f.Rows[0].Groomed))
			assert.Equal(t, tt.source, f.Rows[0].Source)
			if tt.issue != "" {
				require.Len(t, f.Issues, 1)
				assert.Equal(t, tt.issue, f.Issues[0].Code)
			} else {
				assert.Empty(t, f.Issues)
			}
		})
	}
}

func TestFeatureStatusReadError(t *testing.T) {
	root := fixture(t, nil)
	outside := t.TempDir()
	vcstest.Write(t, outside, map[string]string{"context.md": "файл вне проекта"})
	vcstest.Write(t, root, map[string]string{"features/search/tasks.md": ""})
	contextFile := filepath.Join(root, "features", "search", "context.md")
	err := os.Symlink(filepath.Join(outside, "context.md"), contextFile)
	require.NoError(t, err)

	out, code, err := exec(t, "feature", "status", "search", "--json", "--root", root)
	assert.Equal(t, CodeReadError, code)
	require.ErrorContains(t, err, "за пределы корня")
	assert.Contains(t, out, `"groomed": null`)
	assert.Contains(t, out, `"code": "unreadable"`)
	assert.NotContains(t, out, "файл вне проекта")

	client := newSubprocessSDD(t, root).connect(t, nil)
	client.send(t, "partial", "feature/status", map[string]string{"name": "search"})
	msg := client.response(t, "partial")
	msg.failure(t, -32000, "")
	require.Equal(t, CodeReadError, msg.Error.Data.SDDCode)
	require.JSONEq(t, out, string(msg.Error.Data.Partial))
	client.close(t)
}

func TestFeatureStatusFromRegistryToArchive(t *testing.T) {
	files := map[string]string{
		"features/search/context.md": "Сотрудники ищут письма по теме.\n",
		"features/search/tasks.md":   "- [ ] demo - Сделать поиск deps: none\n",
		"openspec/.keep":             "",
		"a.go":                       "package a\n",
	}
	root := vcstest.Init(t, files)
	planned := unchangedFeatureStatus(t, root)
	require.Len(t, planned[0].Rows, 1)
	assert.Equal(t, "planned", planned[0].Rows[0].Source)
	assert.JSONEq(t, "false", string(planned[0].Rows[0].Groomed))
	assert.JSONEq(t, "null", string(planned[0].Rows[0].Report))
	assert.NoDirExists(t, filepath.Join(root, ".sdd"))

	const base = "openspec/changes/demo/"
	const reportFile = base + "report.md"
	freeText := "# Report\n\nПояснение человека.\n"
	openQuestions := openTasks + "\n## Open questions\n\n- [ ] Уточнить постановку.\n"
	vcstest.Commit(t, root, map[string]string{
		base + "proposal.md": "## Mode\n\ninteractive\n",
		base + "tasks.md":    openQuestions,
	})
	active := unchangedFeatureStatus(t, root)
	require.Len(t, active[0].Rows, 1)
	assert.Equal(t, "active", active[0].Rows[0].Source)
	assert.Equal(t, "missing", active[0].Rows[0].ReportState)
	assert.JSONEq(t, "null", string(active[0].Rows[0].Report))
	assert.JSONEq(t, "false", string(active[0].Rows[0].Groomed))

	mustRun(t, root, "step", "start", "demo", "1")
	wt := fixtureChangeWorktree(root, "demo")
	vcstest.Write(t, wt, map[string]string{"a.go": "package a // шаг\n"})
	mustRun(t, root, "step", "finish", "demo", "1")
	mustRun(t, root, "gate", "accept", "demo", "1", "--reason", "проверка приёмки")
	acceptedReport := readFile(t, wt, reportFile)
	report := freeText + "\n" + acceptedReport
	vcstest.Write(t, wt, map[string]string{base + "tasks.md": openTasks, reportFile: report})

	linked := unchangedFeatureStatus(t, root)
	require.Len(t, linked[0].Rows, 1)
	row := linked[0].Rows[0]
	assert.Equal(t, "active", row.Source)
	assert.Equal(t, filepath.Join(wt, reportFile), row.ReportPath)
	assert.JSONEq(t, "true", string(row.Groomed))
	var linkedReport gate.AcceptedReport
	require.NoError(t, json.Unmarshal(row.Report, &linkedReport))
	require.NotNil(t, linkedReport.Last)
	assert.Equal(t, 1, linkedReport.Count)
	assert.Equal(t, "1", linkedReport.Last.Step)
	assert.Equal(t, 1, linkedReport.Last.Attempt)
	assert.False(t, linkedReport.Last.Time.IsZero())

	sdd := newSubprocessSDD(t, root)
	client := sdd.connect(t, nil)
	result := client.call(t, "feature/status", map[string]string{"name": "search"})
	require.JSONEq(t, string(sdd.run(t, "feature", "status", "search", "--json")), string(result))
	client.close(t)

	vcstest.Write(t, root, map[string]string{reportFile: report})
	require.NoError(t, os.Remove(filepath.Join(wt, reportFile)))
	linkedMissing := unchangedFeatureStatus(t, root)
	require.Len(t, linkedMissing[0].Rows, 1)
	assert.Equal(t, filepath.Join(wt, reportFile), linkedMissing[0].Rows[0].ReportPath)
	assert.Equal(t, "missing", linkedMissing[0].Rows[0].ReportState)
	assert.JSONEq(t, "null", string(linkedMissing[0].Rows[0].Report))
	vcstest.Write(t, wt, map[string]string{reportFile: report})

	archive := "openspec/changes/archive/2026-11-25-demo/"
	archiveReport := strings.Replace(report, "попытка 1", "попытка 4", 1)
	require.NotEqual(t, report, archiveReport)
	vcstest.Write(t, root, map[string]string{
		archive + "proposal.md": readFile(t, root, base+"proposal.md"),
		archive + "tasks.md":    openTasks,
		archive + "report.md":   archiveReport,
	})
	for _, file := range []string{base + "proposal.md", base + "tasks.md", reportFile, base} {
		require.NoError(t, os.Remove(filepath.Join(root, file)))
	}
	archived := unchangedFeatureStatus(t, root)
	require.Len(t, archived[0].Rows, 1)
	assert.Equal(t, "archived", archived[0].Rows[0].Source)
	assert.Equal(t, archive+"report.md", archived[0].Rows[0].ReportPath)
	var readArchive gate.AcceptedReport
	require.NoError(t, json.Unmarshal(archived[0].Rows[0].Report, &readArchive))
	require.NotNil(t, readArchive.Last)
	assert.Equal(t, 1, readArchive.Count)
	assert.Equal(t, 4, readArchive.Last.Attempt)

	human := mustRun(t, root, "feature", "status", "search")
	assert.Contains(t, human, "search — постановка проработана")
	assert.Contains(t, human, "(в архиве)")
	assert.Contains(t, human, "принято шагов — 1")
}

func TestMonorepoRunAndFeatureStatus(t *testing.T) {
	const (
		messages = "projects/messages"
		feed     = "projects/feed"
		change   = "openspec/changes/search"
	)
	files := map[string]string{}
	for _, projectPath := range []string{messages, feed} {
		files[projectPath+"/features/inbox/context.md"] = "Поиск по входящим сообщениям.\n"
		files[projectPath+"/features/inbox/tasks.md"] = "- [ ] search - Сделать поиск deps: none\n"
		files[projectPath+"/"+change+"/proposal.md"] = "## Mode\n\ninteractive\n"
		files[projectPath+"/"+change+"/tasks.md"] = openTasks
		files[projectPath+"/sdd.yaml"] = "checks:\n  fast:\n    - {name: project-local, run: 'test -f output.txt'}\n"
	}
	main := vcstest.Init(t, files)
	bin := t.TempDir()
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
cat >/dev/null
printf 'результат\n' > output.txt
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "pi"), []byte(script), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	type projectRun struct {
		root, workProject, id, out string
	}
	runs := make(map[string]projectRun)
	for _, projectPath := range []string{feed, messages} {
		root := filepath.Join(main, projectPath)
		out, code := run(t, root, "step", "run", "search", "1", "--agent", "pi", "--json")
		require.Equal(t, CodeGatePending, code, out)
		record := reviewRunOutput(t, out)
		require.NotEmpty(t, record.ID)
		state := fixtureScopePath(main, projectPath)
		workProject := filepath.Join(state, "wt", "search", projectPath)
		assert.FileExists(t, filepath.Join(workProject, "output.txt"))
		assert.FileExists(t, filepath.Join(state, "runs", record.ID+".yaml"))
		runs[projectPath] = projectRun{root, workProject, record.ID, out}
	}
	origin, sibling := runs[messages], runs[feed]
	require.NotEqual(t, origin.id, sibling.id)
	for _, tc := range []struct{ own, foreign projectRun }{{origin, sibling}, {sibling, origin}} {
		shown := mustRun(t, tc.own.workProject, "run", "show", tc.own.id, "--json")
		assert.JSONEq(t, tc.own.out, shown)
		out, code, err := exec(t, "run", "show", tc.foreign.id, "--root", tc.own.root, "--json")
		require.Error(t, err)
		assert.Equal(t, CodeNotFound, code, out)
		assert.Empty(t, out)
	}

	vcstest.Write(t, sibling.workProject, map[string]string{
		change + "/tasks.md": openTasks + "\n## Open questions\n\n- [ ] Уточнить соседнюю задачу.\n",
	})
	siblingBefore := featureStatus(t, sibling.root, "inbox")
	mustRun(t, origin.root, "gate", "accept", "search", "1")
	originFeature := featureStatus(t, origin.root, "inbox")
	siblingFeature := featureStatus(t, sibling.root, "inbox")

	require.Len(t, originFeature, 1)
	require.Len(t, originFeature[0].Rows, 1)
	own := originFeature[0].Rows[0]
	assert.Equal(t, filepath.Join(origin.workProject, change), own.SourcePath)
	assert.Equal(t, filepath.Join(origin.workProject, change, "report.md"), own.ReportPath)
	assert.Equal(t, "present", own.ReportState)
	assert.JSONEq(t, "true", string(own.Groomed))
	require.Len(t, siblingFeature, 1)
	require.Len(t, siblingFeature[0].Rows, 1)
	other := siblingFeature[0].Rows[0]
	assert.Equal(t, siblingBefore, siblingFeature)
	assert.Equal(t, filepath.Join(sibling.workProject, change), other.SourcePath)
	assert.Equal(t, "missing", other.ReportState)
	assert.JSONEq(t, "false", string(other.Groomed))
	assert.Contains(t, other.GroomedReason, "открытые вопросы")
}

// unchangedFeatureStatus checks .sdd/ too: git status misses new and modified files there.
func unchangedFeatureStatus(t *testing.T, root string) []featureStatusView {
	t.Helper()
	before := featureFiles(t, root)
	got := featureStatus(t, root)
	assert.Equal(t, before, featureFiles(t, root))
	return got
}

func featureFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		require.NoError(t, err)
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			files[file] = "каталог"
			return nil
		}
		content, err := os.ReadFile(file)
		require.NoError(t, err)
		files[file] = "файл: " + string(content)
		return nil
	})
	require.NoError(t, err)
	return files
}

func TestFeatureStatusRejectsAnUnrelatedWorktree(t *testing.T) {
	root := gitProject(t, openTasks)
	vcstest.Write(t, root, map[string]string{
		"features/search/context.md": "Сотрудники ищут письма по теме.\n",
		"features/search/tasks.md":   "- [ ] demo - Сделать поиск deps: none\n",
	})
	mustRun(t, root, "step", "start", "demo", "1")
	wt := fixtureChangeWorktree(root, "demo")
	vcstest.Git(t, wt, "switch", "-c", "unrelated")

	out, code, err := exec(t, "feature", "status", "search", "--json", "--root", root)
	assert.Equal(t, CodeReadError, code)
	require.ErrorContains(t, err, "открыта вне ветки")
	assert.Contains(t, out, `"groomed": null`)
	assert.NotContains(t, out, "sourcePath")
}

func TestFeatureReportIssue(t *testing.T) {
	root := fixture(t, map[string]string{"demo": openTasks})
	report := "openspec/changes/demo/report.md"
	vcstest.Write(t, root, map[string]string{
		"features/search/context.md": "Сотрудники ищут письма по теме.\n",
		"features/search/tasks.md":   "- [ ] demo - Сделать поиск deps: none\n",
		report:                       "# Report\n\n## 1. Шаг — accepted\n\n- шаг: `1`, попытка abc\n",
	})
	result := featureStatus(t, root, "search")
	require.Len(t, result[0].Rows, 1)
	assert.JSONEq(t, "null", string(result[0].Rows[0].Report))
	assert.Equal(t, "invalid", result[0].Rows[0].ReportState)
	assert.JSONEq(t, "true", string(result[0].Groomed))
	require.Len(t, result[0].Issues, 1)
	assert.Equal(t, report, result[0].Issues[0].Path)
	assert.Equal(t, 5, result[0].Issues[0].Line)
}

func TestFeatureGuideExamples(t *testing.T) {
	root := fixture(t, nil)
	t.Chdir(t.TempDir())
	example := regexp.MustCompile(`(?s)~~~markdown\n(.*?)~~~`)
	featureText, code, err := exec(t, "feature", "guide", "feature")
	require.NoError(t, err)
	assert.Equal(t, CodeOK, code)
	featureDocs := example.FindAllStringSubmatch(featureText, -1)
	require.Len(t, featureDocs, 2)
	changeText, code, err := exec(t, "feature", "guide", "change")
	require.NoError(t, err)
	assert.Equal(t, CodeOK, code)
	changeDocs := example.FindAllStringSubmatch(changeText, -1)
	require.Len(t, changeDocs, 3)
	vcstest.Write(t, root, map[string]string{
		"features/mail-search/context.md":                              featureDocs[0][1],
		"features/mail-search/tasks.md":                                featureDocs[1][1],
		"openspec/changes/mail-search-index/proposal.md":               changeDocs[0][1],
		"openspec/changes/mail-search-index/specs/mail-search/spec.md": changeDocs[1][1],
		"openspec/changes/mail-search-index/tasks.md":                  changeDocs[2][1],
	})
	mustRun(t, root, "lint", "mail-search-index", "--strict")
	view := featureStatus(t, root, "mail-search")
	require.Len(t, view[0].Rows, 2)
	assert.Empty(t, view[0].Issues)
	assert.Contains(t, view[0].Rows[0].GroomedReason, "открытые вопросы")
	assert.Equal(t, "planned", view[0].Rows[1].Source)
	_, code, err = exec(t, "feature", "guide", "unknown")
	assert.Equal(t, CodeUsage, code)
	require.ErrorContains(t, err, "feature и change")
}
