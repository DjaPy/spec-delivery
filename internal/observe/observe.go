// Package observe monitors saved project state: artifacts, gates, and runs.
// The server and sdd watch use the same observer implementation, so both see
// updates written by other CLI commands.
package observe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/DjaPy/gokit-services/pkg/periodic"

	"github.com/djapy/spec-delivery/internal/gate"
)

// PollInterval is the default polling interval. Reads do not overlap: by
// default, periodic skips ticks while the previous poll is still running.
const PollInterval = 500 * time.Millisecond

type Event struct {
	Method string
	Params any
}

type StateChanged struct {
	Initial bool `json:"initial"`
}

type GatePending struct {
	Change  string `json:"change"`
	Step    string `json:"step"`
	Attempt int    `json:"attempt"`
	Post    string `json:"post"`
}

type RunProgress struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Phase string `json:"phase"`
	State string `json:"state"`
}

type snapshot struct {
	artifacts string
	git       string
	worktrees string
	records   string
	gates     map[string]gate.Gate
	runs      map[string]gate.RunHeader
}

type Observer struct {
	root string
	seen snapshot
}

func New(root string) *Observer {
	return &Observer{root: root}
}

// Baseline captures the initial snapshot without publishing its differences.
func (o *Observer) Baseline(ctx context.Context) error {
	_, err := o.Poll(ctx)
	return err
}

// Poll returns events from sources it read successfully, even if another
// source failed. A failed source keeps its previous snapshot until a read succeeds.
func (o *Observer) Poll(ctx context.Context) ([]Event, error) {
	cur := o.seen
	var problems []error
	readSource(&cur.artifacts, &problems, func() (string, error) {
		return projectFingerprint(ctx, o.root)
	})
	location, err := gate.OpenObservation(ctx, o.root)
	if err != nil {
		problems = append(problems, fmt.Errorf("найти сохранённое состояние: %w", err))
	} else {
		readSource(&cur.git, &problems, func() (string, error) {
			return gitFingerprint(ctx, location.Repo)
		})
		readState(ctx, location, &cur, &problems)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("наблюдение прервано: %w", err)
	}
	events := diff(o.seen, cur)
	o.seen = cur
	return events, errors.Join(problems...)
}

func readState(ctx context.Context, location gate.Observation, cur *snapshot, problems *[]error) {
	state, err := location.StatePath(ctx)
	if err != nil {
		*problems = append(*problems, err)
		return
	}
	readSource(&cur.gates, problems, func() (map[string]gate.Gate, error) {
		return indexGates(location)
	})
	readSource(&cur.runs, problems, func() (map[string]gate.RunHeader, error) {
		return indexRuns(location)
	})
	readSource(&cur.records, problems, func() (string, error) {
		return recordsFingerprint(ctx, state)
	})
	readSource(&cur.worktrees, problems, func() (string, error) {
		return worktreeFingerprint(ctx, location.Repo, state)
	})
}

func readSource[T any](prev *T, problems *[]error, read func() (T, error)) {
	value, err := read()
	if err != nil {
		*problems = append(*problems, err)
		return
	}
	*prev = value
}

func indexGates(location gate.Observation) (map[string]gate.Gate, error) {
	gates, err := location.SavedGates()
	if err != nil {
		return nil, fmt.Errorf("прочитать сохранённые гейты: %w", err)
	}
	byKey := make(map[string]gate.Gate, len(gates))
	for _, g := range gates {
		key := g.Change + "/" + g.Step
		byKey[key] = g
	}
	return byKey, nil
}

func indexRuns(location gate.Observation) (map[string]gate.RunHeader, error) {
	runs, err := location.SavedRuns()
	if err != nil {
		return nil, fmt.Errorf("прочитать сохранённые прогоны: %w", err)
	}
	byID := make(map[string]gate.RunHeader, len(runs))
	for _, r := range runs {
		byID[r.ID] = r
	}
	return byID, nil
}

// Service wraps the observer in a gokit-services periodic service.
func (o *Observer) Service(emit func(context.Context, []Event) error, logger *slog.Logger) *periodic.Service {
	fn := func(ctx context.Context) error {
		events, err := o.Poll(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Warn("наблюдение: источник не прочитан", "error", err)
		}
		if len(events) == 0 {
			return nil
		}
		return emit(ctx, events)
	}
	return periodic.New(PollInterval, fn, periodic.WithLogger(logger))
}

func (s snapshot) equal(other snapshot) bool {
	knownRuns := (s.runs == nil) == (other.runs == nil)
	return s.artifacts == other.artifacts && s.git == other.git && s.worktrees == other.worktrees &&
		s.records == other.records && reflect.DeepEqual(s.gates, other.gates) && knownRuns && maps.Equal(s.runs, other.runs)
}

func diff(prev, cur snapshot) []Event {
	if prev.equal(cur) {
		return nil
	}
	events := []Event{{Method: "state/changed", Params: StateChanged{}}}
	if prev.gates != nil {
		events = gateEvents(events, prev.gates, cur.gates)
	}
	if prev.runs != nil {
		for _, id := range slices.Sorted(maps.Keys(cur.runs)) {
			r := cur.runs[id]
			if pr, ok := prev.runs[id]; !ok || pr != r {
				events = append(events, Event{Method: "run/progress", Params: RunProgress{
					ID: r.ID, Kind: r.Kind, Phase: r.Phase, State: r.State,
				}})
			}
		}
	}
	return events
}

func gateEvents(events []Event, prev, cur map[string]gate.Gate) []Event {
	for _, key := range slices.Sorted(maps.Keys(cur)) {
		g := cur[key]
		a, ok := g.Current()
		if !ok || a.State != gate.StatePending || a.Post == "" || a.Number < 1 {
			continue
		}
		pg := prev[key]
		pa, _ := pg.Current()
		if pa.State != a.State || pa.Number != a.Number || pa.Post != a.Post {
			events = append(events, Event{Method: "gate/pending", Params: GatePending{
				Change: g.Change, Step: g.Step, Attempt: a.Number, Post: a.Post,
			}})
		}
	}
	return events
}
