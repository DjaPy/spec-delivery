package execgroup_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

func TestLargeInputDoesNotWaitForDescendant(t *testing.T) {
	req := execgroup.Request{
		Path: "/bin/sh", Args: []string{"-c", "exec 3<&0; /bin/sleep 10 <&3 & exit 0"},
		Dir: t.TempDir(), Input: strings.Repeat("задание\n", 128<<10), Timeout: 2 * time.Second,
	}
	result, err := execgroup.Execute(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, execgroup.Passed, result.State)
}
