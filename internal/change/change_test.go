package change

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/workflow-sdd/internal/model"
)

func writeChange(t *testing.T, tasks, proposal string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo-change")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for name, body := range map[string]string{TasksFile: tasks, ProposalFile: proposal} {
		if body != "" {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
		}
	}
	return dir
}

func TestLoadCombinesTasksAndMode(t *testing.T) {
	dir := writeChange(t,
		"## 1. Impl\n\n- [x] сделано\n- [ ] не сделано\n\n## Review\n\n- [ ] ревью\n",
		"## Mode\n\ninteractive — человек рядом\n")

	c, err := Load(dir)
	require.NoError(t, err)

	assert.Equal(t, "demo-change", c.Name)
	assert.Equal(t, model.ModeInteractive, c.Mode.Value)
	assert.Equal(t, model.ReadyNo, c.Verdict.Ready)
	assert.Len(t, c.Sections, 2)
}

func TestLoadWithoutFiles(t *testing.T) {
	dir := writeChange(t, "", "")

	c, err := Load(dir)
	require.NoError(t, err)
	assert.Empty(t, c.Sections)
	assert.Equal(t, model.ReasonNoTasks, c.Verdict.Reason)
	assert.Equal(t, model.ReasonModeMissing, c.Mode.Reason)
}

func TestMode(t *testing.T) {
	cases := []struct {
		name     string
		proposal string
		value    string
		reason   string
	}{
		{
			name:     "токен с пояснением",
			proposal: "## Mode\n\nautonomous — рядом нет человека\n",
			value:    model.ModeAutonomous,
		},
		{
			name:     "другой регистр заголовка и токена",
			proposal: "## MODE\n\nInteractive\n",
			value:    model.ModeInteractive,
		},
		{
			name:     "пояснение вместо токена",
			proposal: "## Mode\n\nв основном autonomous\n",
			reason:   model.ReasonModeUnrecognized,
		},
		{
			name:     "раздела нет",
			proposal: "# Proposal\n\n## Why\n\nтекст\n",
			reason:   model.ReasonModeMissing,
		},
		{
			name:     "раздел пуст",
			proposal: "## Mode\n\n## Impact\n\ninteractive\n",
			reason:   model.ReasonModeUnrecognized,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Load(writeChange(t, "", c.proposal))
			require.NoError(t, err)
			assert.Equal(t, c.value, got.Mode.Value)
			assert.Equal(t, c.reason, got.Mode.Reason)
		})
	}
}
