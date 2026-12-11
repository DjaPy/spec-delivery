package cliout

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
)

type checkResult struct {
	Name       string       `json:"name"`
	Run        string       `json:"run"`
	State      checks.State `json:"state"`
	Exit       checkExit    `json:"exit"`
	DurationMs int64        `json:"durationMs"`
	Tail       string       `json:"tail"`
}

type checkDoc struct {
	Schema    int           `json:"schema"`
	Root      string        `json:"root"`
	Level     checks.Level  `json:"level"`
	Tree      string        `json:"tree"`
	TreeAfter nullable      `json:"treeAfter"`
	State     checks.State  `json:"state"`
	Started   time.Time     `json:"started"`
	Finished  time.Time     `json:"finished"`
	Checks    []checkResult `json:"checks"`
}

type checkExit struct {
	value  int
	exited bool
}

func (e checkExit) MarshalJSON() ([]byte, error) {
	if !e.exited {
		return []byte(jsonNull), nil
	}
	data, err := json.Marshal(e.value)
	if err != nil {
		return nil, fmt.Errorf(jsonErr, err)
	}
	return data, nil
}

func CheckJSON(w io.Writer, root string, run checks.Run) error {
	doc := checkDoc{
		Schema:   CheckSchema,
		Root:     root,
		Level:    run.Level,
		Tree:     run.Tree,
		State:    run.State,
		Started:  run.Started,
		Finished: run.Finished,
		Checks:   make([]checkResult, 0, len(run.Checks)),
	}
	if run.TreeAfter != run.Tree {
		doc.TreeAfter = nullable(run.TreeAfter)
	}
	for _, c := range run.Checks {
		item := checkResult{
			Name:       c.Name,
			Run:        c.Run,
			State:      c.State,
			Exit:       checkExit{value: c.Exit, exited: c.Exited},
			DurationMs: c.Duration.Milliseconds(),
			Tail:       c.Tail,
		}
		doc.Checks = append(doc.Checks, item)
	}
	return writeJSON(w, doc)
}

func Check(w io.Writer, run checks.Run) error {
	for _, c := range run.Checks {
		if _, err := fmt.Fprintf(w, "%s  %s  %s\n", Printable(c.Name), c.State, c.Duration); err != nil {
			return fmt.Errorf("вывод: %w", err)
		}
		if c.State != checks.StatePassed && c.Tail != "" {
			for _, line := range strings.Split(c.Tail, "\n") {
				if _, err := fmt.Fprintf(w, "  %s\n", Printable(line)); err != nil {
					return fmt.Errorf("вывод: %w", err)
				}
			}
		}
	}
	if run.State == checks.StateInvalid {
		_, err := fmt.Fprintf(
			w,
			"%s  %s → %s\nИзменения: git diff --stat %s %s\n",
			run.State,
			gate.ShortHash(run.Tree),
			gate.ShortHash(run.TreeAfter),
			run.Tree,
			run.TreeAfter,
		)
		if err != nil {
			return fmt.Errorf("вывод: %w", err)
		}
		return nil
	}
	_, err := fmt.Fprintf(w, "%s  %s\n", run.State, gate.ShortHash(run.Tree))
	if err != nil {
		return fmt.Errorf("вывод: %w", err)
	}
	return nil
}
