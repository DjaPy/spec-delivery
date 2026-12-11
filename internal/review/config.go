package review

import (
	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/checks"
)

type Direction string

const (
	Spec  Direction = "spec"
	Code  Direction = "code"
	Tests Direction = "tests"
)

type Reviewer struct {
	Direction Direction
	Agent     agents.ID
	Model     string
}

func Reviewers(config checks.ReviewConfig, agent agents.ID, model string) [3]Reviewer {
	options := [3]checks.Reviewer{config.Spec, config.Code, config.Tests}
	directions := [3]Direction{Spec, Code, Tests}
	var reviewers [3]Reviewer
	for i, option := range options {
		selected := option.Agent
		if selected == "" {
			selected = agent
		}
		chosenModel := option.Model
		if chosenModel == "" && selected == agent {
			chosenModel = model
		}
		reviewers[i] = Reviewer{Direction: directions[i], Agent: selected, Model: chosenModel}
	}
	return reviewers
}
