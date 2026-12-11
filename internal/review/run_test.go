package review_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/execgroup"
	"github.com/djapy/spec-delivery/internal/guard"
	"github.com/djapy/spec-delivery/internal/review"
)

type reviewExecutor func(context.Context, agents.Request) (agents.Result, error)

func (reviewExecutor) Preflight(context.Context) error { return nil }

func (e reviewExecutor) Launch(ctx context.Context, request agents.Request) (agents.Result, error) {
	result, err := e(ctx, request)
	return result, err
}

func TestRunReviewers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout bool
		keep    bool
		want    [3]execgroup.State
	}{
		{"три завершённых проверки", false, false, [3]execgroup.State{execgroup.Passed, execgroup.Passed, execgroup.Passed}},
		{"превышение времени останавливает остальные", true, false,
			[3]execgroup.State{execgroup.Timeout, execgroup.Interrupted, execgroup.Interrupted}},
		{"готовый отчёт переживает отмену", true, true,
			[3]execgroup.State{execgroup.Timeout, execgroup.Passed, execgroup.Interrupted}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			started := make(chan struct{}, 3)
			allStarted := make(chan struct{})
			go func() {
				for range 3 {
					select {
					case <-started:
					case <-ctx.Done():
						return
					}
				}
				close(allStarted)
			}()
			directions := [3]review.Direction{review.Spec, review.Code, review.Tests}
			var jobs [3]review.Job
			for i, direction := range directions {
				jobs[i] = review.Job{
					Reviewer: review.Reviewer{Direction: direction, Agent: agents.Pi},
					Input:    agents.Request{Dir: t.TempDir()},
					Executor: reviewExecutor(func(work context.Context, req agents.Request) (agents.Result, error) {
						started <- struct{}{}
						select {
						case <-allStarted:
						case <-work.Done():
							return agents.Result{State: execgroup.Interrupted}, nil
						}
						if tc.timeout {
							if direction == review.Spec {
								return agents.Result{State: execgroup.Timeout}, nil
							}
							<-work.Done()
							if !tc.keep || direction != review.Code {
								return agents.Result{State: execgroup.Interrupted}, nil
							}
						}
						report := `{"status":"complete","summary":"Проверено","covered":[],"findings":[]}`
						err := os.WriteFile(filepath.Join(req.Dir, guard.ReviewResultFile), []byte(report), 0o600)
						if err != nil {
							return agents.Result{State: execgroup.Failed}, nil
						}
						return agents.Result{State: execgroup.Passed}, nil
					}),
				}
			}

			outcomes, err := review.Run(ctx, jobs, review.Evidence{})

			require.NoError(t, err)
			require.NoError(t, ctx.Err())
			for i, outcome := range outcomes {
				assert.Equal(t, directions[i], outcome.Direction)
				assert.Equal(t, tc.want[i], outcome.State, outcome.Reason)
				if tc.want[i] == execgroup.Passed {
					assert.NotNil(t, outcome.Report)
				}
			}
		})
	}
}
