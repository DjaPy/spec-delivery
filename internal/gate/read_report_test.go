package gate

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadAcceptedReport(t *testing.T) {
	details := "- снапшоты: `0123456789ab` → `cdef01234567`\n- изменено файлов: 2\n"
	first := "## 1. Реализация — accepted\n\n- шаг: `1`, попытка 2\n- время: 2026-11-24T12:10:00Z\n"
	second := "## Review — accepted\n\n- шаг: `review`, попытка 1\n- время: 2026-11-24T11:20:00Z\n" + details
	tests := []struct {
		name     string
		data     string
		count    int
		lastStep string
		attempt  int
		time     string
		line     int
	}{
		{
			name:  "две записи и пояснение",
			data:  "# Report\n\nПояснение автора.\n\n" + first + details + "\n## Обсуждение\nТекст.\n\n" + second,
			count: 2, lastStep: "review", attempt: 1, time: "2026-11-24T11:20:00Z",
		},
		{
			name:  "пример в блоке кода",
			data:  "~~~markdown\n" + second + "~~~\n\n" + first + details,
			count: 1, lastStep: "1", attempt: 2, time: "2026-11-24T12:10:00Z",
		},
		{name: "только текст", data: "# Report\n\nПояснение автора.\n"},
		{name: "оборвана запись", data: first, line: 1},
		{name: "отсутствует время", data: first + details + "\n## Review — accepted\n", line: 8},
		{name: "повторное время", data: first + "- время: 2026-11-25T13:10:00Z\n", line: 5},
		{name: "некорректная попытка", data: strings.Replace(first, "попытка 2", "попытка +2", 1), line: 3},
		{name: "неизвестный шаг", data: strings.Replace(first, "`1`", "`unknown`", 1), line: 3},
		{name: "шаг расходится с заголовком", data: strings.Replace(first, "`1`", "`review`", 1), line: 3},
		{name: "дважды указан шаг", data: first + "- шаг: `1`, попытка 3\n" + details, line: 5},
		{name: "некорректное время", data: strings.Replace(first, "12:10:00Z", "99:10:00Z", 1), line: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			summary, problem := ReadAcceptedReport([]byte(tt.data))
			assert.Equal(t, tt.line, problem.Line)
			assert.Equal(t, tt.count, summary.Count)
			if tt.lastStep == "" {
				assert.Nil(t, summary.Last)
				return
			}
			require.NotNil(t, summary.Last)
			assert.Equal(t, tt.lastStep, summary.Last.Step)
			assert.Equal(t, tt.attempt, summary.Last.Attempt)
			assert.Equal(t, tt.time, summary.Last.Time.Format(time.RFC3339))
		})
	}
}
