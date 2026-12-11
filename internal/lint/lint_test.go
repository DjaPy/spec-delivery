package lint

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/project"
)

// Находка описывается текстом строки, на которую должна указывать, а не её
// номером: номер поехал бы от любой правки документа выше по файлу.
type want struct {
	rule  string
	level Level
	file  string
	at    string
}

type place struct {
	rule  string
	level Level
	file  string
	line  int
}

func changePaths(name string) (tasks, proposal string) {
	tasks = project.ArtifactPath(name, change.TasksFile)
	proposal = project.ArtifactPath(name, change.ProposalFile)
	return tasks, proposal
}

func changeFS(docs map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for file, content := range docs {
		if content != "" {
			fsys[file] = &fstest.MapFile{Data: []byte(content)}
		}
	}
	return fsys
}

func lineOf(t *testing.T, doc, fragment string) int {
	t.Helper()
	if fragment == "" {
		return 0
	}

	found := 0
	for i, line := range strings.Split(doc, "\n") {
		if strings.Contains(line, fragment) {
			require.Zero(t, found, "строка %q встречается в документе не один раз", fragment)
			found = i + 1
		}
	}
	require.NotZero(t, found, "строки %q нет в документе", fragment)
	return found
}

func places(findings []Finding) []place {
	out := make([]place, 0, len(findings))
	for _, f := range findings {
		out = append(out, place{rule: f.Rule, level: f.Level, file: f.File, line: f.Line})
	}
	return out
}

func TestRules(t *testing.T) {
	changeName := "demo"
	tasksPath, proposalPath := changePaths(changeName)

	goodProposal := "# Proposal\n\n" +
		"## Mode\n\n" +
		"interactive — человек рядом\n"
	goodTasks := "# Tasks\n\n" +
		"## 1. Каркас\n\n" +
		"- [x] 1.1 сделать\n\n" +
		"## 2. Правила\n\n" +
		"- [ ] 2.1 сделать\n\n" +
		"## Review\n\n" +
		"- [ ] R1 ревью\n\n" +
		"## Acceptance\n\n" +
		"- [ ] A1 принять\n"
	fixes := "\n## Acceptance fixes\n\n- [ ] F1 починить\n"
	rerun := "- [ ] F2 Re-run review on fixes\n"

	cases := []struct {
		name     string
		tasks    string
		proposal string
		want     []want
	}{
		{
			name:     "оформленный по правилам change",
			tasks:    goodTasks,
			proposal: goodProposal,
		},
		{
			name:     "незнакомый заголовок",
			tasks:    strings.Replace(goodTasks, "## Review", "## Questions from review", 1),
			proposal: goodProposal,
			want: []want{
				{rule: RuleUnknownSection, level: LevelError, file: tasksPath, at: "## Questions from review"},
				{rule: RuleReviewMissing, level: LevelError, file: tasksPath},
			},
		},
		{
			name:     "пропуск в нумерации разделов",
			tasks:    strings.Replace(goodTasks, "## 2. Правила", "## 3. Правила", 1),
			proposal: goodProposal,
			want:     []want{{rule: RuleImplNumbering, level: LevelError, file: tasksPath, at: "## 3. Правила"}},
		},
		{
			name:     "повторённый заголовок",
			tasks:    goodTasks + "\n## review\n\n- [ ] R2 ещё раз\n",
			proposal: goodProposal,
			want:     []want{{rule: RuleDuplicateSection, level: LevelError, file: tasksPath, at: "## review"}},
		},
		{
			name:     "нет раздела ревью",
			tasks:    strings.Replace(goodTasks, "## Review\n\n- [ ] R1 ревью\n\n", "", 1),
			proposal: goodProposal,
			want:     []want{{rule: RuleReviewMissing, level: LevelError, file: tasksPath}},
		},
		{
			name: "работа после ревью и раздел без задач",
			tasks: "# Tasks\n\n" +
				"## 1. Каркас\n\n" +
				"- [x] 1.1 сделать\n\n" +
				"## Review\n\n" +
				"- [ ] R1 ревью\n\n" +
				"## 2. Правила\n\n" +
				"- [ ] 2.1 сделать\n\n" +
				"## Manual\n",
			proposal: goodProposal,
			want: []want{
				{rule: RuleSectionOrder, level: LevelWarning, file: tasksPath, at: "## 2. Правила"},
				{rule: RuleEmptySection, level: LevelWarning, file: tasksPath, at: "## Manual"},
			},
		},
		{
			name:     "раздел правок с перезапуском ревью",
			tasks:    goodTasks + fixes + rerun,
			proposal: goodProposal,
		},
		{
			name:     "раздел правок без перезапуска ревью",
			tasks:    goodTasks + fixes,
			proposal: goodProposal,
			want:     []want{{rule: RuleFixesMissingRerun, level: LevelError, file: tasksPath, at: "F1 починить"}},
		},
		{
			name:     "задача до первого заголовка",
			tasks:    strings.Replace(goodTasks, "# Tasks\n", "# Tasks\n\n- [ ] ничей пункт\n", 1),
			proposal: goodProposal,
			want:     []want{{rule: RuleTasksOutsideSection, level: LevelError, file: tasksPath, at: "ничей пункт"}},
		},
		{
			name: "чекбоксы, которых не увидит ядро",
			tasks: "# Tasks\n\n" +
				"## 1. Каркас\n\n" +
				"| - [ ] в таблице | завтра |\n" +
				"* [ ] другой маркер\n" +
				"- [~] своя отметка\n" +
				"- [x] 1.1 сделать\n\n" +
				"## Review\n\n" +
				"- [ ] R1 ревью\n",
			proposal: goodProposal,
			want: []want{
				{rule: RuleHiddenCheckbox, level: LevelWarning, file: tasksPath, at: "в таблице"},
				{rule: RuleNonstandardCheckbox, level: LevelWarning, file: tasksPath, at: "другой маркер"},
				{rule: RuleNonstandardCheckbox, level: LevelWarning, file: tasksPath, at: "своя отметка"},
			},
		},
		{
			name: "пример внутри блока кода",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать\n",
				"```markdown\n* [~] пример\n## Выдуманный раздел\n```\n\n- [x] 1.1 сделать\n", 1),
			proposal: goodProposal,
		},
		{
			name: "ссылка после маркера списка",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать",
				"- [x] 1.1 сделать по [спеке](spec.md)", 1),
			proposal: goodProposal,
		},
		{
			name: "нет обоих файлов",
			want: []want{
				{rule: RuleTasksMissing, level: LevelError, file: tasksPath},
				{rule: RuleProposalMissing, level: LevelError, file: proposalPath},
			},
		},
		{
			name:     "режим не из словаря",
			tasks:    goodTasks,
			proposal: strings.Replace(goodProposal, "interactive — человек рядом", "делаем вручную", 1),
			want:     []want{{rule: RuleModeUnrecognized, level: LevelError, file: proposalPath, at: "делаем вручную"}},
		},
		{
			name:     "нет раздела с режимом",
			tasks:    goodTasks,
			proposal: strings.Replace(goodProposal, "## Mode", "## Why", 1),
			want:     []want{{rule: RuleModeMissing, level: LevelError, file: proposalPath}},
		},
		{
			name: "незакрытый блок кода заглушает остальные правила",
			tasks: "# Tasks\n\n## 1. Каркас\n\n| - [ ] в таблице |\n\n- [x] 1.1 сделать\n\n" +
				"```\nпример\n",
			proposal: goodProposal,
			want:     []want{{rule: RuleUnclosedFence, level: LevelError, file: tasksPath, at: "```"}},
		},
		{
			name:     "ни одной задачи",
			tasks:    "# Tasks\n\n## 1. Каркас\n\n## Review\n",
			proposal: goodProposal,
			want:     []want{{rule: RuleNoTasks, level: LevelError, file: tasksPath}},
		},
		{
			name: "без пробела после скобок ядро задачу не посчитает",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать",
				"- [ ]1.2 без пробела\n- [x] 1.1 сделать", 1),
			proposal: goodProposal,
			want: []want{
				{rule: RuleNonstandardCheckbox, level: LevelWarning, file: tasksPath, at: "1.2 без пробела"},
			},
		},
		{
			name: "длинная отметка тоже похожа на задачу",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать",
				"| - [wip] в таблице |\n-[wip] без пробела\n- [x] 1.1 сделать", 1),
			proposal: goodProposal,
			want: []want{
				{rule: RuleHiddenCheckbox, level: LevelWarning, file: tasksPath, at: "в таблице"},
				{rule: RuleNonstandardCheckbox, level: LevelWarning, file: tasksPath, at: "без пробела"},
			},
		},
		{
			name: "пояснение шаблона не поглощает список задач",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать",
				"<!-- пояснение шаблона -->\n- [x] 1.1 сделать", 1),
			proposal: goodProposal,
		},
		{
			name: "строка с чекбоксом в тексте не задача",
			tasks: strings.Replace(goodTasks, "# Tasks\n",
				"# Tasks\n\nФормат реестра: `- [ ] change deps: none`.\n", 1),
			proposal: goodProposal,
		},
		{
			name: "ссылка в угловых скобках не открывает HTML-блок",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать",
				"<https://example.com>\n- [x] 1.1 сделать", 1),
			proposal: goodProposal,
		},
		{
			name: "HTML-состояние не протекает через блок кода",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать",
				"<div>\n\n```\nпример\n```\n\n- [x] 1.1 сделать", 1),
			proposal: goodProposal,
		},
		{
			name: "чекбокс в HTML-блоке ядро считает",
			tasks: strings.Replace(goodTasks, "- [x] 1.1 сделать",
				"<div>\n* [~] 1.1 сделать", 1),
			proposal: goodProposal,
			want: []want{
				{rule: RuleNonstandardCheckbox, level: LevelWarning, file: tasksPath, at: "1.1 сделать"},
			},
		},
		{
			name: "правки перед работами без раздела ревью",
			tasks: "# Tasks\n\n## Acceptance fixes\n\n- [ ] F1 Re-run review on fixes\n\n" +
				"## 1. Каркас\n\n- [ ] 1.1 сделать\n",
			proposal: goodProposal,
			want: []want{
				{rule: RuleSectionOrder, level: LevelWarning, file: tasksPath, at: "## 1. Каркас"},
				{rule: RuleReviewMissing, level: LevelError, file: tasksPath},
			},
		},
		{
			name: "закомментированный шаблон не виден ни ядру, ни правилам",
			tasks: strings.Replace(goodTasks, "## Review",
				"<!--\n## 7. Шаблон\n```\n* [~] пример\n-->\n\n## Review", 1),
			proposal: goodProposal,
		},
		{
			name:     "комментарий в конце строки задачи не прячет задачу",
			tasks:    strings.Replace(goodTasks, "- [ ] 2.1 сделать", "- [ ] 2.1 сделать <!-- заметка -->", 1),
			proposal: goodProposal,
		},
		{
			name:     "открытие комментария в тексте задачи не съедает файл",
			tasks:    strings.Replace(goodTasks, "- [ ] 2.1 сделать", "- [ ] 2.1 экранировать `<!--`", 1),
			proposal: goodProposal,
		},
		{
			name:     "незакрытый комментарий заглушает остальные правила",
			tasks:    strings.Replace(goodTasks, "## Review", "<!-- черновик\n\n## Review", 1),
			proposal: goodProposal,
			want:     []want{{rule: RuleUnclosedComment, level: LevelError, file: tasksPath, at: "<!-- черновик"}},
		},
		{
			name:     "режим с пояснением в комментарии распознан",
			tasks:    goodTasks,
			proposal: strings.Replace(goodProposal, "interactive — человек рядом", "autonomous <!-- выбрано -->", 1),
		},
		{
			name:     "незакрытый блок кода после раздела режима",
			tasks:    goodTasks,
			proposal: goodProposal + "\n```\nкод\n",
			want:     []want{{rule: RuleUnclosedFence, level: LevelError, file: proposalPath, at: "```"}},
		},
		{
			name:     "комментарий в хвосте заголовка ревью",
			tasks:    strings.Replace(goodTasks, "## Review", "## Review <!-- три фокуса -->", 1),
			proposal: goodProposal,
		},
		{
			name:     "комментарий в хвосте заголовка режима",
			tasks:    goodTasks,
			proposal: strings.Replace(goodProposal, "## Mode", "## Mode <!-- autonomous | interactive -->", 1),
		},
		{
			name:     "комментарий в хвосте пункта перезапуска ревью",
			tasks:    goodTasks + fixes + "- [ ] F2 Re-run review on fixes <!-- после F1 -->\n",
			proposal: goodProposal,
		},
		{
			name:     "пустой комментарий не открывает блок",
			tasks:    strings.Replace(goodTasks, "## Review", "<!-->\n\n## Review", 1),
			proposal: goodProposal,
		},
		{
			name:     "ссылка-сноска после маркера списка",
			tasks:    strings.Replace(goodTasks, "# Tasks\n", "# Tasks\n\n- [RFC 7231][rfc] про коды ответа\n", 1),
			proposal: goodProposal,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			docs := map[string]string{tasksPath: c.tasks, proposalPath: c.proposal}

			findings := Check(changeFS(docs), changeName)

			expected := make([]place, 0, len(c.want))
			for _, w := range c.want {
				line := lineOf(t, docs[w.file], w.at)
				expected = append(expected, place{rule: w.rule, level: w.level, file: w.file, line: line})
			}

			assert.ElementsMatch(t, expected, places(findings))
			for _, f := range findings {
				assert.Equal(t, changeName, f.Change)
				assert.NotEmpty(t, f.Message)
			}
		})
	}
}

func TestUnreadableArtifactGivesOneFinding(t *testing.T) {
	changeName := "broken"
	tasksPath, proposalPath := changePaths(changeName)
	tasks := "# Tasks\n\n## 1. Каркас\n\n- [ ] 1.1 сделать\n\n## Review\n\n- [ ] R1 ревью\n"
	proposal := "# Proposal\n\n## Mode\n\nautonomous\n"

	cases := []struct {
		name   string
		fsys   fstest.MapFS
		want   []place
		reason string
	}{
		{
			name: "tasks.md — симлинк за корень",
			fsys: fstest.MapFS{
				tasksPath:    {Mode: fs.ModeSymlink, Data: []byte("../../../../outside.md")},
				proposalPath: {Data: []byte(proposal)},
			},
			want:   []place{{rule: RuleUnreadable, level: LevelError, file: tasksPath}},
			reason: "путь уходит за пределы корня проекта",
		},
		{
			name: "proposal.md — не обычный файл",
			fsys: fstest.MapFS{
				tasksPath:    {Data: []byte(tasks)},
				proposalPath: {Mode: fs.ModeNamedPipe},
			},
			want:   []place{{rule: RuleUnreadable, level: LevelError, file: proposalPath}},
			reason: "не обычный файл",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			findings := Check(c.fsys, changeName)

			assert.Equal(t, c.want, places(findings))
			require.Len(t, findings, 1)
			assert.Equal(t, "артефакт не читается: "+c.reason, findings[0].Message)
		})
	}
}

func TestOnlyTaskLikeLinesAreKept(t *testing.T) {
	changeName := "long"
	tasksPath, _ := changePaths(changeName)
	emptyLines := 100_000
	tasks := "## 1. Каркас\n" + strings.Repeat("\n", emptyLines) +
		"- [ ] 1.1 сделать\n| - [ ] в таблице |\nпросто текст\n"
	fsys := changeFS(map[string]string{tasksPath: tasks})

	f := loadTasks(fileReader(fsys), changeName)

	require.True(t, f.parsed())
	assert.Len(t, f.boxes, 2, "в памяти только строки, похожие на задачу")
}

func TestRegistryCoversRuleTableOnce(t *testing.T) {
	expected := map[string]Level{
		RuleUnreadable:          LevelError,
		RuleTasksMissing:        LevelError,
		RuleProposalMissing:     LevelError,
		RuleUnclosedFence:       LevelError,
		RuleUnclosedComment:     LevelError,
		RuleNoTasks:             LevelError,
		RuleUnknownSection:      LevelError,
		RuleDuplicateSection:    LevelError,
		RuleTasksOutsideSection: LevelError,
		RuleImplNumbering:       LevelError,
		RuleReviewMissing:       LevelError,
		RuleFixesMissingRerun:   LevelError,
		RuleModeMissing:         LevelError,
		RuleModeUnrecognized:    LevelError,
		RuleHiddenCheckbox:      LevelWarning,
		RuleNonstandardCheckbox: LevelWarning,
		RuleEmptySection:        LevelWarning,
		RuleSectionOrder:        LevelWarning,
	}

	registry := map[string]Level{}
	for _, r := range rules {
		_, repeated := registry[r.id]
		require.False(t, repeated, "правило %s заведено дважды", r.id)
		registry[r.id] = r.level
	}

	assert.Equal(t, expected, registry)
}

type countingFS struct {
	fs.FS
	reads map[string]int
}

func (c *countingFS) Open(name string) (fs.File, error) {
	c.reads[name]++
	file, err := c.FS.Open(name)
	if err != nil {
		return nil, fmt.Errorf("открыть %s: %w", name, err)
	}
	return file, nil
}

func (c *countingFS) Stat(name string) (fs.FileInfo, error) {
	info, err := fs.Stat(c.FS, name)
	if err != nil {
		return nil, fmt.Errorf("сведения о %s: %w", name, err)
	}
	return info, nil
}

func (c *countingFS) Lstat(name string) (fs.FileInfo, error) {
	info, err := fs.Lstat(c.FS, name)
	if err != nil {
		return nil, fmt.Errorf("сведения о %s: %w", name, err)
	}
	return info, nil
}

func (c *countingFS) ReadLink(name string) (string, error) {
	target, err := fs.ReadLink(c.FS, name)
	if err != nil {
		return "", fmt.Errorf("прочитать ссылку %s: %w", name, err)
	}
	return target, nil
}

func TestArtifactsAreLeftUntouched(t *testing.T) {
	changeName := "readonly"
	tasksPath, proposalPath := changePaths(changeName)

	docs := map[string]string{
		tasksPath:    "# Tasks\n\n## 1. Каркас\n\n- [ ] 1.1 сделать\n\n## Manual\n",
		proposalPath: "# Proposal\n\n## Mode\n\nделаем вручную\n",
	}

	root := t.TempDir()
	for file, content := range docs {
		require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(file)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(content), 0o600))
	}

	findings := Check(os.DirFS(root), changeName)
	require.NotEmpty(t, findings)

	for file, content := range docs {
		after, readErr := os.ReadFile(filepath.Join(root, file))
		require.NoError(t, readErr)
		assert.Equal(t, content, string(after), file)
	}
}

func TestEachFileIsReadOnceAndOrderIsStable(t *testing.T) {
	changeName := "stable"
	tasksPath, proposalPath := changePaths(changeName)
	runs := 2

	tasks := "# Tasks\n\n## 2. Правила\n\n| - [ ] в таблице |\n\n- [ ] 2.1 сделать\n\n## Manual\n"
	proposal := "# Proposal\n\n## Mode\n\nautonomous\n"
	fsys := &countingFS{
		FS:    changeFS(map[string]string{tasksPath: tasks, proposalPath: proposal}),
		reads: map[string]int{},
	}

	results := make([][]Finding, 0, runs)
	for range runs {
		findings := Check(fsys, changeName)
		require.NotEmpty(t, findings)
		results = append(results, findings)
	}

	assert.Equal(t, results[0], results[1])
	assert.True(t, slices.IsSortedFunc(results[0], func(a, b Finding) int {
		return cmp.Or(strings.Compare(a.File, b.File), a.Line-b.Line)
	}))

	for _, file := range []string{tasksPath, proposalPath} {
		assert.Equal(t, runs, fsys.reads[file], file)
	}
}
