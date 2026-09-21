package cliout

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/workflow-sdd/internal/model"
)

func change(name string, verdict model.Verdict, mode model.Mode, sections ...model.Section) model.Change {
	return model.Change{Name: name, Sections: sections, Mode: mode, Verdict: verdict}
}

func TestStatusJSONContract(t *testing.T) {
	cases := []struct {
		name   string
		change model.Change
		want   map[string]any
	}{
		{
			name:   "готов",
			change: change("alpha", model.Verdict{Ready: model.ReadyYes}, model.Mode{Value: model.ModeAutonomous}),
			want: map[string]any{
				"ready": true,
				"mode":  map[string]any{"value": "autonomous"},
			},
		},
		{
			name: "не готов — причина обязательна",
			change: change("beta",
				model.Verdict{Ready: model.ReadyNo, Reason: model.ReasonOpenWork, Sections: []string{"Review"}},
				model.Mode{Value: model.ModeInteractive}),
			want: map[string]any{
				"ready":         false,
				"readyReason":   "open-work",
				"readySections": []any{"Review"},
			},
		},
		{
			name: "невыводимо — ready и mode едут как null",
			change: change("gamma",
				model.Verdict{Ready: model.ReadyUnknown, Reason: model.ReasonUnclosedFence},
				model.Mode{Reason: model.ReasonModeMissing}),
			want: map[string]any{
				"ready":       nil,
				"readyReason": "unclosed-fence",
				"mode":        map[string]any{"value": nil, "reason": "mode-missing"},
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, StatusJSON(&buf, "/root", []model.Change{c.change}, false))

			var doc struct {
				Schema  int              `json:"schema"`
				Root    string           `json:"root"`
				Changes []map[string]any `json:"changes"`
			}
			require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))

			assert.Equal(t, Schema, doc.Schema)
			assert.Equal(t, "/root", doc.Root)
			require.Len(t, doc.Changes, 1)

			for key, want := range c.want {
				assert.Equal(t, want, doc.Changes[0][key], "поле %s", key)
			}
			assert.NotContains(t, doc.Changes[0], "sections", "разделы отдаются только с details")
		})
	}
}

func TestStatusJSONIsSingleDocument(t *testing.T) {
	var buf bytes.Buffer
	changes := []model.Change{
		change("alpha", model.Verdict{Ready: model.ReadyYes}, model.Mode{Value: model.ModeAutonomous}),
		change("beta", model.Verdict{Ready: model.ReadyYes}, model.Mode{Value: model.ModeAutonomous}),
	}
	require.NoError(t, StatusJSON(&buf, "/root", changes, false))

	dec := json.NewDecoder(&buf)
	var first any
	require.NoError(t, dec.Decode(&first))
	assert.False(t, dec.More(), "в stdout ровно один документ")
}

func TestVersionJSON(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, VersionJSON(&buf, "1.2.3"))

	var doc map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	assert.Equal(t, map[string]any{"version": "1.2.3", "statusSchema": float64(Schema)}, doc)
}

func TestStatusHumanOutput(t *testing.T) {
	long := "1. очень длинный заголовок раздела, который не помещается в колонку"
	c := change("alpha",
		model.Verdict{Ready: model.ReadyNo, Reason: model.ReasonOpenWork, Sections: []string{"Review"}},
		model.Mode{Value: model.ModeInteractive},
		model.Section{Heading: long, Kind: model.KindImpl, Number: 1, Total: 2, Done: 2},
		model.Section{Heading: "Review", Kind: model.KindReview, Total: 1, Open: 1},
		model.Section{Heading: "Open questions", Kind: model.KindQuestions, Total: 3, Open: 3},
	)

	var buf bytes.Buffer
	require.NoError(t, Status(&buf, []model.Change{c}, true))
	out := buf.String()

	assert.Contains(t, out, "работа агента:  открыто 1 из 3")
	assert.Contains(t, out, "работа человека: открыто 3 из 3")
	assert.NotContains(t, out, "\x1b[", "вывод не в терминал — стили сняты")

	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		assert.NotContains(t, line, "\n")
	}
	assert.Contains(t, out, "…", "длинный заголовок обрезан")
	assert.Len(t, strings.Split(strings.TrimSpace(out), "\n"), 7,
		"четыре строки шапки и по одной на раздел: перенос сломал бы таблицу")
}

func TestStatusWithoutChanges(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Status(&buf, nil, false))
	assert.Equal(t, "активных change'ей нет\n", buf.String())
}
