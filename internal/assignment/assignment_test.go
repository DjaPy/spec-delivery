package assignment_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/assignment"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
)

func TestSelectedSection(t *testing.T) {
	for _, tt := range []struct {
		name   string
		refine gate.Refine
		repair bool
		want   string
	}{
		{name: "раздел", want: "Выполни задачи"},
		{name: "доработка", refine: "code", want: "Доработка этого же раздела"},
		{name: "исправление", repair: true, want: "Однократное исправление"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := assignment.Request{
				Change: "example", Step: "1", Refine: tt.refine, Repair: tt.repair,
				Tasks: []byte("## 1. Первый\n- [ ] Рабочая задача\n## 2. Второй\n- [ ] Следующая задача\n" +
					"## Acceptance\n- [ ] Задача человека\n"),
			}
			if tt.refine != "" {
				req.Comments = []gate.Comment{{From: 3, Attempt: 4, File: "code.go", Line: 7, Text: "Сохранить отступ"}}
			}
			if tt.repair {
				req.Checks = checks.Run{State: checks.StateFailed, Tree: "tree", Checks: []checks.Result{
					{Name: "сборка", State: checks.StateFailed, Tail: "строка ошибки"},
				}}
			}
			text, err := assignment.Text(req)
			require.NoError(t, err)
			for _, want := range []string{tt.want, "Рабочая задача", "отмечать задачи человека", "принимать результат самостоятельно"} {
				assert.Contains(t, text, want)
			}
			assert.NotContains(t, text, "Следующая задача")
			assert.NotContains(t, text, "Задача человека")
			if tt.refine != "" {
				assert.Contains(t, text, "строка 7, попытка 3")
				assert.Contains(t, text, "Сохранить отступ")
			}
			if tt.repair {
				assert.Contains(t, text, "строка ошибки")
			}
		})
	}
}
