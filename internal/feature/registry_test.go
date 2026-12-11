package feature

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistryUsesMarkdownScanner(t *testing.T) {
	data := []byte(`# Реестр
<!--
- [ ] hidden - Комментарий deps: none
-->
~~~markdown
- [ ] example - Пример deps: none
~~~
- [x] search-ui - Показать deps: в подсказке deps: search-index, auth <!-- пояснение -->
- [ ] search-index - Добавить индекс deps: none
- [?] broken - Исправить deps: none
~~~markdown
`)
	file := "features/search/tasks.md"
	rows, issues := ParseRegistry(data, file)
	require.Len(t, rows, 2)
	assert.Equal(t, Row{
		Change: "search-ui", Intent: "Показать deps: в подсказке", Line: 8, Done: true,
		Dependencies: []string{"search-index", "auth"},
	}, rows[0])
	assert.Equal(t, Row{Change: "search-index", Intent: "Добавить индекс", Line: 9, Dependencies: []string{}}, rows[1])

	require.Len(t, issues, 2)
	assert.Equal(t, file, issues[0].Path)
	assert.Equal(t, 10, issues[0].Line)
	assert.Equal(t, "registry-row", issues[0].Code)
	assert.Equal(t, 11, issues[1].Line)
	assert.Equal(t, "unclosed-fence", issues[1].Code)
}

func TestArchivedNamesUseOneIdentifier(t *testing.T) {
	files := fstest.MapFS{
		"openspec/changes/archive/2026-11-25-demo/tasks.md": {},
		"openspec/changes/archive/legacy/tasks.md":          {},
	}
	index, err := loadSources(files)
	require.NoError(t, err)
	assert.Equal(t, sourceArchived, index.state("demo"))
	assert.Equal(t, sourcePlanned, index.state("2026-11-25-demo"))
	assert.Equal(t, sourceArchived, index.state("legacy"))
}

func TestRegistryDependencyDiagnostics(t *testing.T) {
	data := []byte(`- [ ] first - Первый deps: second, external-active, external-archive
- [ ] second - Второй deps: first, missing
- [ ] first - Дубль deps: none
`)
	file := "features/search/tasks.md"
	rows, issues := ParseRegistry(data, file)
	require.Empty(t, issues)

	index := sourceIndex{
		active:   map[string]bool{"external-active": true},
		archived: map[string][]string{"external-archive": {"archive/2026-11-25-external-archive"}},
	}
	issues = dependencyIssues(rows, file, index)
	require.Len(t, issues, 3)
	assert.Equal(t, "duplicate-change", issues[0].Code)
	assert.Equal(t, 3, issues[0].Line)
	assert.Equal(t, "unknown-dependency", issues[1].Code)
	assert.Equal(t, 2, issues[1].Line)
	assert.Equal(t, "dependency-cycle", issues[2].Code)
	assert.Equal(t, 2, issues[2].Line)
	assert.Equal(t, file, issues[2].Path)
	assert.Contains(t, issues[2].Message, "first → second → first")
}
