package cliout

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/checks"
)

func TestCheckInvalidOutput(t *testing.T) {
	before := strings.Repeat("a", 40)
	after := strings.Repeat("b", 40)
	run := checks.Run{
		Tree: before, TreeAfter: after, State: checks.StateInvalid,
		Checks: []checks.Result{{Name: "test", State: checks.StatePassed, Duration: 2 * time.Second}},
	}
	var out bytes.Buffer
	require.NoError(t, Check(&out, run))
	assert.Contains(t, out.String(), "test  passed  2s")
	assert.Contains(t, out.String(), "git diff --stat "+before+" "+after)
}
