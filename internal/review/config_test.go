package review_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/review"
)

func TestReviewers(t *testing.T) {
	config := checks.ReviewConfig{
		Spec: checks.Reviewer{Model: "explicit"},
		Code: checks.Reviewer{Agent: agents.Pi},
	}

	got := review.Reviewers(config, agents.Codex, "command")

	assert.Equal(t, [3]review.Reviewer{
		{Direction: review.Spec, Agent: agents.Codex, Model: "explicit"},
		{Direction: review.Code, Agent: agents.Pi},
		{Direction: review.Tests, Agent: agents.Codex, Model: "command"},
	}, got)
}
