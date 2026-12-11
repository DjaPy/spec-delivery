package tasksmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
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
			name: "комментарий в хвосте заголовка и задачи не мешает разбору",
			doc:  "## Review <!-- три фокуса -->\n\n- [x] R1 ревью <!-- после F1 -->\n",
			want: []model.Section{
				{Heading: "Review", Kind: model.KindReview, Line: 1, Total: 1, Done: 1},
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
			sections, unclosed := Parse([]byte(c.doc))
			require.Zero(t, unclosed)
			assert.Equal(t, c.want, sections)
		})
	}
}

func TestParseUnclosedFence(t *testing.T) {
	doc := "## 1. Impl\n- [x] a\n\n```\nпример\n\n## Acceptance fixes\n- [ ] важная правка\n"
	fenceLine := 4

	_, unclosed := Parse([]byte(doc))
	assert.Equal(t, mdscan.Unclosed{Fence: fenceLine}, unclosed)
}

func TestParseCheckbox(t *testing.T) {
	cases := []struct {
		name   string
		line   string
		want   Checkbox
		parsed bool
		done   bool
		looks  bool
	}{
		{
			name:   "обычная открытая задача",
			line:   "- [ ] 1.1 сделать",
			want:   Checkbox{Marker: "-", Box: " ", Text: "1.1 сделать"},
			parsed: true,
			looks:  true,
		},
		{
			name:   "закрытая задача в верхнем регистре",
			line:   "  - [X] готово",
			want:   Checkbox{Marker: "-", Box: "X", Text: "готово"},
			parsed: true,
			done:   true,
			looks:  true,
		},
		{
			name:   "чужой маркер списка",
			line:   "* [ ] сделать",
			want:   Checkbox{Marker: "*", Box: " ", Text: "сделать"},
			parsed: true,
			looks:  true,
		},
		{
			name:   "своя отметка",
			line:   "- [~] в работе",
			want:   Checkbox{Marker: "-", Box: "~", Text: "в работе"},
			parsed: true,
			looks:  true,
		},
		{
			name:   "задача без текста",
			line:   "- [ ]",
			want:   Checkbox{Marker: "-", Box: " "},
			parsed: true,
			looks:  true,
		},
		{
			name:  "нет пробела после скобок",
			line:  "- [ ]сделать",
			looks: true,
		},
		{
			name:  "чекбокс в ячейке таблицы",
			line:  "| - [ ] сделать | завтра |",
			looks: true,
		},
		{
			name: "ссылка после маркера списка",
			line: "- [спека](spec.md) — читать",
		},
		{
			name: "чекбокс внутри предложения",
			line: "Формат реестра: `- [ ] change deps: none`.",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			box, ok := ParseCheckbox(c.line)

			assert.Equal(t, c.parsed, ok)
			if c.parsed {
				assert.Equal(t, c.want, box)
				assert.Equal(t, c.done, box.Done())
			}
			assert.Equal(t, c.looks, LooksLikeCheckbox(c.line), "LooksLikeCheckbox")
		})
	}
}

func TestClearMarks(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "отметки любых видов", in: "- [x] a\n* [X] b\n  + [~] c\n", want: "- [ ] a\n* [ ] b\n  + [ ] c\n"},
		{
			name: "текст и ссылки не трогаются",
			in:   "Текст [x] внутри\n- [ссылка](url)\n",
			want: "Текст [x] внутри\n- [ссылка](url)\n",
		},
		{name: "пустой чекбокс в конце строки", in: "- [x]\n", want: "- [ ]\n"},
		{name: "открытая задача остаётся открытой", in: "- [ ] a\n", want: "- [ ] a\n"},
		{
			name: "пример в блоке кода — текст",
			in:   "- [x] a\n```\n- [x] пример\n```\n",
			want: "- [ ] a\n```\n- [x] пример\n```\n",
		},
		{name: "закомментированная задача — текст", in: "<!--\n- [x] старое\n-->\n", want: "<!--\n- [x] старое\n-->\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClearMarks([]byte(tc.in))

			assert.Equal(t, tc.want, string(got))
		})
	}
}
