package mdscan

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func walk(t *testing.T, doc string) []Line {
	t.Helper()
	var lines []Line
	unclosed := Walk([]byte(doc), func(l Line) {
		lines = append(lines, l)
	})
	require.Zero(t, unclosed)
	return lines
}

func headings(lines []Line) []string {
	var out []string
	for _, l := range lines {
		if l.Heading != "" {
			out = append(out, l.Heading)
		}
	}
	return out
}

func fenced(lines []Line) []bool {
	out := make([]bool, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.Fenced)
	}
	return out
}

func TestHeadingsOnlySecondLevel(t *testing.T) {
	lines := walk(t, "# Tasks\n## 1. Impl  \n### Details\n#### Deeper\n##NoSpace\n## Review\n")
	assert.Equal(t, []string{"1. Impl", "Review"}, headings(lines))
}

func TestFencedBlocksAreMarkedNotHeadings(t *testing.T) {
	lines := walk(t, "## 1. Impl\n"+
		"текст\n"+
		"```markdown\n"+
		"## Review\n"+
		"пример\n"+
		"```\n"+
		"~~~\n"+
		"## Manual\n"+
		"~~~\n"+
		"## Acceptance\n")

	assert.Equal(t, []string{"1. Impl", "Acceptance"}, headings(lines))
	for _, l := range lines {
		if l.Text == "пример" || l.Text == "## Review" || l.Text == "## Manual" {
			assert.True(t, l.Fenced, "строка %d", l.Num)
		}
	}
}

func TestEveryLineIsVisited(t *testing.T) {
	lines := walk(t, "# Tasks\n```\nпример\n```\n## Review\n")
	require.Len(t, lines, 5)
	for i, l := range lines {
		assert.Equal(t, i+1, l.Num)
	}
	assert.Equal(t, []bool{false, true, true, true, false}, fenced(lines))
}

func TestTableAndHTMLLines(t *testing.T) {
	lines := walk(t, "| - [ ] задача | срок |\n"+
		"<ul>\n"+
		"- [ ] задача\n"+
		"</ul>\n"+
		"\n"+
		"- [ ] задача\n")

	assert.True(t, lines[0].Table)
	for _, l := range lines[1:4] {
		assert.True(t, l.HTML, "строка %d", l.Num)
	}
	assert.False(t, lines[5].HTML)
	assert.False(t, lines[5].Table)
}

func TestComments(t *testing.T) {
	cases := []struct {
		name     string
		doc      string
		headings []string
		comment  []int
		counted  []string
	}{
		{
			name:     "однострочный комментарий не поглощает список",
			doc:      "<!-- пояснение шаблона -->\n## Review\n- [ ] R1\n",
			headings: []string{"Review"},
			comment:  []int{1},
			counted:  []string{"- [ ] R1"},
		},
		{
			name:     "заголовок внутри комментария не раздел",
			doc:      "<!--\n## 1. Шаблон\n- [ ] пример\n-->\n## 1. Работы\n- [ ] настоящая\n",
			headings: []string{"1. Работы"},
			comment:  []int{1, 2, 3, 4},
			counted:  []string{"- [ ] настоящая"},
		},
		{
			name:     "забор внутри комментария не забор",
			doc:      "<!--\nПиши так:\n```\nmake test\n-->\n## Review\n- [ ] R1\n",
			headings: []string{"Review"},
			comment:  []int{1, 2, 3, 4, 5},
			counted:  []string{"- [ ] R1"},
		},
		{
			name:     "предел сканера: комментарий внутри открытого HTML-блока всё равно комментарий",
			doc:      "<div>\n<!--\n- [ ] пример\n-->\n- [ ] в блоке\n",
			headings: nil,
			comment:  []int{2, 3, 4},
			counted:  []string{"- [ ] в блоке"},
		},
		{
			name:     "комментарий в конце строки задачи вырезается из текста",
			doc:      "## 1. Работы\n- [ ] 1.1 задача <!-- заметка -->\n",
			headings: []string{"1. Работы"},
			comment:  nil,
			counted:  []string{"- [ ] 1.1 задача"},
		},
		{
			name:     "комментарий в конце заголовка не часть заголовка",
			doc:      "## Review <!-- три фокуса -->\n- [ ] R1\n",
			headings: []string{"Review"},
			comment:  nil,
			counted:  []string{"- [ ] R1"},
		},
		{
			name:     "пустой комментарий закрыт на той же строке",
			doc:      "<!-->\n- [ ] видна\n",
			headings: nil,
			comment:  []int{1},
			counted:  []string{"- [ ] видна"},
		},
		{
			name:     "комментарий из одного дефиса закрыт на той же строке",
			doc:      "<!--->\n- [ ] видна\n",
			headings: nil,
			comment:  []int{1},
			counted:  []string{"- [ ] видна"},
		},
		{
			name:     "таб в отступе даёт четыре колонки, комментарий не открывается",
			doc:      "- [ ] 1.1 a\n\t<!--\n- [ ] 1.2 b\n",
			headings: nil,
			comment:  nil,
			counted:  []string{"- [ ] 1.1 a", "- [ ] 1.2 b"},
		},
		{
			name:     "открытие посреди текста не открывает комментарий",
			doc:      "## 1. Работы\n- [ ] 1.1 экранировать `<!--`\n## Review\n- [ ] R1\n",
			headings: []string{"1. Работы", "Review"},
			comment:  nil,
			counted:  []string{"- [ ] 1.1 экранировать `<!--`", "- [ ] R1"},
		},
		{
			name:     "блок кончается на строке с закрытием, даже если дальше новое открытие",
			doc:      "<!--\nx --> y <!--\n- [ ] видна\n",
			headings: nil,
			comment:  []int{1, 2},
			counted:  []string{"- [ ] видна"},
		},
		{
			name:     "второе открытие на однострочном комментарии блок не продлевает",
			doc:      "<!-- a --> <!-- b\n- [ ] видна\n",
			headings: nil,
			comment:  []int{1},
			counted:  []string{"- [ ] видна"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lines := walk(t, c.doc)

			var (
				comment []int
				counted []string
			)
			for _, l := range lines {
				if l.Comment {
					comment = append(comment, l.Num)
					continue
				}
				if !l.Fenced && strings.HasPrefix(l.Text, "- [") {
					counted = append(counted, l.Text)
				}
			}

			assert.Equal(t, c.headings, headings(lines))
			assert.Equal(t, c.comment, comment, "строки комментария")
			assert.Equal(t, c.counted, counted, "строки, которые увидит ядро")
		})
	}
}

func TestUnclosedBlockNamesOpeningLine(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want Unclosed
	}{
		{
			name: "забор",
			doc:  "## 1. Impl\n- [ ] 1.1 a\n```\nпример\n",
			want: Unclosed{Fence: 3},
		},
		{
			name: "комментарий",
			doc:  "## 1. Impl\n- [x] 1.1 a\n<!-- черновик\n## Review\n- [ ] R1\n",
			want: Unclosed{Comment: 3},
		},
		{
			name: "всё закрыто",
			doc:  "## 1. Impl\n```\nпример\n```\n<!--\nчерновик\n-->\n",
			want: Unclosed{},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Walk([]byte(c.doc), func(Line) {}))
		})
	}
}
