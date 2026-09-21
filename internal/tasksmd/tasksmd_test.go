package tasksmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/workflow-sdd/internal/mdscan"
	"github.com/djapy/workflow-sdd/internal/model"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want []model.Section
	}{
		{
			name: "разделы, вложенные заголовки и словарь",
			doc: "# Tasks\n\n## 2. Parser\n\n- [x] 2.1 сделано\n- [ ] 2.2 не сделано\n\n" +
				"### Details\n\n- [x] 2.3 подпункт\n\n## Questions from review\n\n- [ ] синоним\n",
			want: []model.Section{
				{Heading: "2. Parser", Kind: model.KindImpl, Number: 2, Line: 3, Total: 3, Done: 2, Open: 1},
				{Heading: "Questions from review", Kind: model.KindUnclassified, Line: 12, Total: 1, Open: 1},
			},
		},
		{
			name: "маркеры чекбоксов",
			doc: "## 1. Impl\n- [~] частично\n- [] пустой маркер\n  - [x] вложенный\n" +
				"* [X] звёздочкой\n+ [ ] плюсом\n- обычный пункт списка\n- [ ]\n",
			want: []model.Section{
				{Heading: "1. Impl", Kind: model.KindImpl, Number: 1, Line: 1, Total: 6, Done: 2, Open: 4},
			},
		},
		{
			name: "пример внутри вложенного забора не считается",
			doc:  "## 1. Impl\n- [x] настоящая задача\n\n````markdown\n```\n## Review\n- [ ] пример\n```\n````\n",
			want: []model.Section{
				{Heading: "1. Impl", Kind: model.KindImpl, Number: 1, Line: 1, Total: 1, Done: 1},
			},
		},
		{
			name: "забор с info-строкой не закрывает блок",
			doc:  "## 1. Impl\n- [x] задача\n\n```\ncode\n```go\n- [ ] не задача\n```\n",
			want: []model.Section{
				{Heading: "1. Impl", Kind: model.KindImpl, Number: 1, Line: 1, Total: 1, Done: 1},
			},
		},
		{
			name: "BOM, двойной CR и закрывающая последовательность",
			doc:  "\ufeff## 1. Impl\r\r\n- [x] сделано\r\n\r\n## Review ##\r\n- [ ] ревью\r\n",
			want: []model.Section{
				{Heading: "1. Impl", Kind: model.KindImpl, Number: 1, Line: 1, Total: 1, Done: 1},
				{Heading: "Review", Kind: model.KindReview, Line: 4, Total: 1, Open: 1},
			},
		},
		{
			name: "чекбоксы до первого заголовка образуют преамбулу",
			doc:  "- [ ] задача без раздела\n\n## 1. Impl\n\n- [x] задача\n",
			want: []model.Section{
				{Heading: model.PreambleHeading, Kind: model.KindUnclassified, Total: 1, Open: 1},
				{Heading: "1. Impl", Kind: model.KindImpl, Number: 1, Line: 3, Total: 1, Done: 1},
			},
		},
		{
			name: "текст без чекбоксов преамбулы не создаёт",
			doc:  "# Tasks\n\nвводный абзац\n\n## 1. Impl\n\n- [x] задача\n",
			want: []model.Section{
				{Heading: "1. Impl", Kind: model.KindImpl, Number: 1, Line: 5, Total: 1, Done: 1},
			},
		},
		{
			name: "документ без задач",
			doc:  "# Tasks\n\nничего не запланировано\n",
			want: nil,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sections, err := Parse(strings.NewReader(c.doc))
			require.NoError(t, err)
			assert.Equal(t, c.want, sections)
		})
	}
}

func TestParseUnclosedFence(t *testing.T) {
	doc := "## 1. Impl\n- [x] a\n\n```\nпример\n\n## Acceptance fixes\n- [ ] важная правка\n"

	_, err := Parse(strings.NewReader(doc))
	require.ErrorIs(t, err, mdscan.ErrUnclosedFence)
}
