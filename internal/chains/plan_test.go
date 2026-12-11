package chains

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAddress(t *testing.T) {
	tests := []struct {
		address string
		file    string
	}{
		{"mail-search/index-and-ui", "features/mail-search/chains/index-and-ui.md"},
		{"Почта/Индекс", "features/Почта/chains/Индекс.md"},
		{"one", ""},
		{"one/../two", ""},
		{"one/.two", ""},
		{"one/two/three", ""},
		{"one/two\\three", ""},
		{"/one/two", ""},
	}
	for _, tt := range tests {
		t.Run(tt.address, func(t *testing.T) {
			addr, err := ParseAddress(tt.address)
			if tt.file == "" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.address, addr.String())
			assert.Equal(t, tt.file, addr.Path())
		})
	}
}

func TestParsePlan(t *testing.T) {
	addr := Address{Feature: "mail-search", Name: "index-ui"}
	input := `# Цепочка

Base: main
Claim: free
Block: none

<!-- Base: ignored -->
## Links

~~~markdown
- example - Строка примера
~~~
- index - Сохранить индекс <!-- примечание -->
- ui - Передать поиск

## Log
`
	plan, err := ParsePlan(addr, []byte(input))
	require.NoError(t, err)
	assert.Equal(t, addr, plan.Address)
	assert.Equal(t, "main", plan.Base)
	assert.Equal(t, Local, plan.Coordination)
	assert.Equal(t, Claim{State: Free}, plan.Claim)
	assert.Equal(t, []Link{
		{Change: "index", Handoff: "Сохранить индекс", Line: 13},
		{Change: "ui", Handoff: "Передать поиск", Line: 14},
	}, plan.Links)

	cases := []struct {
		name        string
		old         string
		replacement string
		line        int
		diagnosis   string
	}{
		{"повтор звена", "- ui", "- index", 14, "уже есть в строке 13"},
		{"неверное поле", "Claim: free", "Claim: active", 4, "неверное значение Claim"},
		{"пустой результат", "- ui - Передать поиск", "- ui", 14, "условие передачи результата"},
		{"повтор поля", "Block: none", "Block: none\nBlock: blocked", 6, "уже есть в строке 5"},
		{"нет базы", "Base: main", "", 0, "нет поля или раздела Base"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			data := strings.Replace(input, tt.old, tt.replacement, 1)
			_, err := ParsePlan(addr, []byte(data))
			var problem PlanError
			require.ErrorAs(t, err, &problem)
			assert.Equal(t, addr.Path(), problem.Path)
			assert.Equal(t, tt.line, problem.Line)
			assert.Contains(t, problem.Reason, tt.diagnosis)
		})
	}
}
