package agents

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMissingExecutables(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	sdd := filepath.Join(dir, "sdd")
	for _, tt := range []struct {
		id   ID
		exec Executor
	}{
		{Pi, PiExecutor{SDD: sdd}},
		{OMP, OMPExecutor{SDD: sdd}},
		{Codex, CodexExecutor{SDD: sdd, Root: dir}},
	} {
		t.Run(string(tt.id), func(t *testing.T) {
			err := tt.exec.Preflight(t.Context())
			require.Error(t, err)
		})
	}
}
