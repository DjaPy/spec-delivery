package cliout

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/lint"
	"github.com/djapy/spec-delivery/internal/model"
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
	assert.Equal(t, map[string]any{
		"version":       "1.2.3",
		"statusSchema":  float64(Schema),
		"lintSchema":    float64(LintSchema),
		"gateSchema":    float64(GateSchema),
		"checkSchema":   float64(CheckSchema),
		"runSchema":     float64(RunSchema),
		"featureSchema": float64(FeatureSchema),
		"chainSchema":   float64(ChainSchema),
	}, doc)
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

func TestArtifactTextCannotControlTerminal(t *testing.T) {
	t.Setenv("CLICOLOR_FORCE", "1")
	osc := "\x1b]0;PWNED\x07"
	heading := "Review" + osc

	c := change("alpha"+osc,
		model.Verdict{Ready: model.ReadyNo, Reason: model.ReasonOpenWork, Sections: []string{heading}},
		model.Mode{Value: model.ModeInteractive},
		model.Section{Heading: heading, Kind: model.KindReview, Total: 1, Open: 1},
	)
	f := lint.Finding{
		Change:  "alpha",
		File:    "openspec/changes/alpha" + osc + "/tasks.md",
		Level:   lint.LevelError,
		Rule:    lint.RuleUnknownSection,
		Message: "заголовок " + heading,
	}

	var status, findings bytes.Buffer
	require.NoError(t, Status(&status, []model.Change{c}, true))
	require.NoError(t, Lint(&findings, []lint.Finding{f}))

	for name, out := range map[string]string{"status": status.String(), "lint": findings.String()} {
		assert.NotContains(t, out, "\x1b]", name)
		assert.NotContains(t, out, "\x07", name)
		assert.Contains(t, out, "PWNED", name)
	}
}

func TestStatusWithoutChanges(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Status(&buf, nil, false))
	assert.Equal(t, "активных change'ей нет\n", buf.String())
}

func TestLintJSONContract(t *testing.T) {
	findings := []lint.Finding{
		{
			Change: "demo", File: "openspec/changes/demo/tasks.md", Line: 0,
			Level: lint.LevelError, Rule: "review-missing", Message: "нет раздела ## Review",
		},
		{
			Change: "demo", File: "openspec/changes/demo/tasks.md", Line: 14,
			Level: lint.LevelWarning, Rule: "empty-section", Message: `раздел "Manual" без задач`,
		},
	}

	cases := []struct {
		name     string
		findings []lint.Finding
		want     []any
	}{
		{
			name:     "находок нет — пустой массив",
			findings: nil,
			want:     []any{},
		},
		{
			name:     "у находки все шесть полей",
			findings: findings,
			want: []any{
				map[string]any{
					"change": "demo", "file": "openspec/changes/demo/tasks.md", "line": float64(0),
					"level": "error", "rule": "review-missing", "message": "нет раздела ## Review",
				},
				map[string]any{
					"change": "demo", "file": "openspec/changes/demo/tasks.md", "line": float64(14),
					"level": "warning", "rule": "empty-section", "message": `раздел "Manual" без задач`,
				},
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, LintJSON(&buf, "/root", c.findings))

			var doc struct {
				Schema   int    `json:"schema"`
				Root     string `json:"root"`
				Findings []any  `json:"findings"`
			}
			require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
			assert.Equal(t, LintSchema, doc.Schema)
			assert.Equal(t, "/root", doc.Root)
			assert.Equal(t, c.want, doc.Findings)
		})
	}
}

func TestLintHumanOutput(t *testing.T) {
	cases := []struct {
		name     string
		findings []lint.Finding
		want     string
	}{
		{
			name:     "находок нет",
			findings: nil,
			want:     "находок нет\n",
		},
		{
			name: "находка про файл целиком печатается без номера строки",
			findings: []lint.Finding{
				{File: "tasks.md", Level: lint.LevelError, Rule: "review-missing", Message: "нет раздела ## Review"},
			},
			want: "tasks.md: error review-missing — нет раздела ## Review\n",
		},
		{
			name: "находка про строку печатается с номером",
			findings: []lint.Finding{
				{
					File:    "tasks.md",
					Line:    14,
					Level:   lint.LevelWarning,
					Rule:    "empty-section",
					Message: "раздел без задач",
				},
			},
			want: "tasks.md:14: warning empty-section — раздел без задач\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, Lint(&buf, c.findings))
			assert.Equal(t, c.want, buf.String())
		})
	}
}

func TestTerminalTextIsSanitized(t *testing.T) {
	cases := []struct {
		name string
		in   string
		show func(string) string
		want string
	}{
		{name: "bidi в имени файла", in: "report\u202emd.sh", show: Printable, want: "report�md.sh"},
		{name: "ESC в имени файла", in: "a\x1b]0;x\a.go", show: Printable, want: "a�]0;x�.go"},
		{
			name: "перевод строки из stderr git",
			in:   "fatal: one\nfatal: two",
			show: OneLine,
			want: "fatal: one fatal: two",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.show(tc.in))
		})
	}
}
