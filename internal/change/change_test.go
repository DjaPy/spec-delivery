package change

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/project"
)

func writeChange(t *testing.T, name, tasks, proposal string) fs.FS {
	t.Helper()
	fsys := fstest.MapFS{}
	for file, body := range map[string]string{TasksFile: tasks, ProposalFile: proposal} {
		if body == "" {
			continue
		}
		artifact := project.ArtifactPath(name, file)
		fsys[artifact] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func TestLoadCombinesTasksAndMode(t *testing.T) {
	changeName := "demo-change"
	fsys := writeChange(t, changeName,
		"## 1. Impl\n\n- [x] сделано\n- [ ] не сделано\n\n## Review\n\n- [ ] ревью\n",
		"## Mode\n\ninteractive — человек рядом\n")

	c, err := Load(fsys, changeName)
	require.NoError(t, err)

	assert.Equal(t, changeName, c.Name)
	assert.Equal(t, model.ModeInteractive, c.Mode.Value)
	assert.Equal(t, model.ReadyNo, c.Verdict.Ready)
	assert.Len(t, c.Sections, 2)
}

func TestLoadWithoutFiles(t *testing.T) {
	changeName := "demo-change"
	fsys := writeChange(t, changeName, "", "")

	c, err := Load(fsys, changeName)
	require.NoError(t, err)
	assert.Empty(t, c.Sections)
	assert.Equal(t, model.ReasonNoTasks, c.Verdict.Reason)
	assert.Equal(t, model.ReasonModeMissing, c.Mode.Reason)
}

func TestMode(t *testing.T) {
	changeName := "demo-change"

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
		{
			name:     "токен внутри блока кода не считается",
			proposal: "## Mode\n\n```\nautonomous\n```\n\ninteractive\n",
			value:    model.ModeInteractive,
		},
		{
			name:     "комментарий в строке режима не мешает токену",
			proposal: "## Mode\n\nautonomous <!-- выбрано -->\n",
			value:    model.ModeAutonomous,
		},
		{
			name:     "комментарий в заголовке режима не мешает разделу",
			proposal: "## Mode <!-- autonomous | interactive -->\n\ninteractive\n",
			value:    model.ModeInteractive,
		},
		{
			name:     "незакрытый забор после режима не ломает status",
			proposal: "## Mode\n\ninteractive\n\n```\nкод\n",
			value:    model.ModeInteractive,
		},
		{
			name:     "режим внутри незакрытого забора не виден",
			proposal: "```\n## Mode\n\ninteractive\n",
			reason:   model.ReasonModeMissing,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Load(writeChange(t, changeName, "", c.proposal), changeName)
			require.NoError(t, err)
			assert.Equal(t, c.value, got.Mode.Value)
			assert.Equal(t, c.reason, got.Mode.Reason)
		})
	}
}

func TestParseModeReadsToTheEnd(t *testing.T) {
	proposal := "## Mode\n\ninteractive\n\n```\nкод\n"
	fenceLine := 5

	at, unclosed := ParseMode([]byte(proposal))

	assert.Equal(t, mdscan.Unclosed{Fence: fenceLine}, unclosed)
	assert.Equal(t, model.ModeInteractive, at.Mode.Value)
}
