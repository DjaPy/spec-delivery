package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

func TestExtensionAgentModelOutcome(t *testing.T) {
	const failed = `{"type":"message_end","message":{"role":"assistant","stopReason":"error"}}`
	const recovered = `{"type":"message_end","message":{"role":"assistant","stopReason":"stop"}}`
	const aborted = `{"type":"message_end","message":{"role":"assistant","stopReason":"aborted"}}`
	for _, id := range []ID{Pi, OMP} {
		t.Run(string(id), func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, string(id))
			const script = "#!/bin/sh\nprintf '%s\\n' \"$SDD_TEST_EVENTS\"\n"
			require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			for _, tt := range []struct {
				name, stream string
				state        execgroup.State
				wantError    bool
			}{
				{"ошибка и длинный хвост", failed + "\n" + strings.Repeat("шум\n", 3_000), execgroup.Passed, true},
				{"повтор помог", failed + "\n" + recovered, execgroup.Passed, false},
				{"модель остановлена", aborted, execgroup.Interrupted, false},
			} {
				t.Run(tt.name, func(t *testing.T) {
					t.Setenv("SDD_TEST_EVENTS", tt.stream)
					got, err := launchExtensionAgent(t.Context(), id, nil, Request{Dir: dir, Timeout: 5 * time.Second})
					if tt.wantError {
						require.ErrorContains(t, err, "ошибке обращения к модели")
						assert.NotContains(t, got.Tail, "message_end")
					} else {
						require.NoError(t, err)
					}
					assert.Equal(t, tt.state, got.State)
				})
			}
		})
	}
}
