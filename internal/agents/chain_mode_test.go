package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexChainHookMode(t *testing.T) {
	legacy := codexHook{Enabled: true, TrustStatus: "trusted", Event: "preToolUse", HandlerType: "command",
		Command: CodexHookCommand}
	dynamic := legacy
	dynamic.Command = CodexChainHookCommand
	for _, test := range []struct {
		name       string
		hooks      []codexHook
		autonomous bool
		diagnosis  string
	}{
		{"прежние шаги", []codexHook{legacy}, false, ""},
		{"прежний обработчик не годится для цепочки", []codexHook{legacy}, true, "отключите прежний обработчик"},
		{"режим цепочки", []codexHook{dynamic}, true, ""},
		{"проверяющие с новым обработчиком", []codexHook{dynamic}, false, ""},
		{"оба обработчика", []codexHook{dynamic, legacy}, true, "отключите прежний обработчик"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := verifyCodexHooks(test.hooks, test.autonomous)
			if test.diagnosis != "" {
				require.ErrorContains(t, err, test.diagnosis)
				return
			}
			require.NoError(t, err)
		})
	}
	assert.Equal(t, "--run", Request{Autonomous: true}.guardFlag())
	assert.Equal(t, "--interactive", Request{Autonomous: true, Review: true}.guardFlag())
}
