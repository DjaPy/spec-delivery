package agents

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

type ID string

const (
	Codex ID = "codex"
	Pi    ID = "pi"
	OMP   ID = "omp"

	DefaultTimeout = 30 * time.Minute
)

var IDs = []ID{Codex, Pi, OMP}

func ParseID(value string) (ID, error) {
	id := ID(value)
	if !slices.Contains(IDs, id) {
		return "", fmt.Errorf("исполнитель %q неизвестен: допустимы codex, pi, omp", value)
	}
	return id, nil
}

type Request struct {
	Dir         string
	Prompt      string
	Model       string
	ContextFile string
	RuntimeDir  string
	Timeout     time.Duration
	Review      bool
	Autonomous  bool
}

func launchEnv(review bool) []string {
	env := os.Environ()
	if review {
		env = slices.DeleteFunc(env, func(value string) bool {
			return strings.HasPrefix(value, "RIPGREP_CONFIG_PATH=")
		})
	}
	return env
}

type Result = execgroup.Result

// ReviewPreflight checks whether the agent is ready to run in a separate snapshot directory.
type ReviewPreflight interface {
	PreflightReview(context.Context) error
}

type autonomousPreflight interface {
	PreflightAutonomous(context.Context) error
}

func Verify(ctx context.Context, executor Executor, autonomous bool) error {
	verify := executor.Preflight
	if scoped, ok := executor.(autonomousPreflight); ok && autonomous {
		verify = scoped.PreflightAutonomous
	}
	if err := verify(ctx); err != nil {
		return fmt.Errorf("проверить доступность исполнителя: %w", err)
	}
	return nil
}

func (r Request) guardFlag() string {
	if r.Autonomous && !r.Review {
		return "--run"
	}
	return "--interactive"
}

type Executor interface {
	Preflight(context.Context) error
	Launch(context.Context, Request) (Result, error)
}
