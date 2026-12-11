package checks

import (
	"context"
	"fmt"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/djapy/spec-delivery/internal/execgroup"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	shell     = "sh"
	shellFlag = "-c"

	treeBeforeErr  = "дерево до проверок: %w"
	treeAfterErr   = "дерево после проверок: %w"
	interruptedErr = "прогон прерван: %w"
	notStarted     = "команда не запустилась"
)

type State string

const (
	StatePassed    State = "passed"
	StateFailed    State = "failed"
	StateTimeout   State = "timeout"
	StateError     State = "error"
	StateInvalid   State = "invalid"
	StateUnchecked State = "unchecked"
)

// Exit имеет смысл, только если Exited: процесс, убитый по таймауту или
// сигналом, кода не вернул.
type Result struct {
	Name     string        `yaml:"name"`
	Run      string        `yaml:"run"`
	State    State         `yaml:"state"`
	Exited   bool          `yaml:"exited"`
	Exit     int           `yaml:"exit"`
	Duration time.Duration `yaml:"duration"`
	Tail     string        `yaml:"tail"`
}

// Кавычки сохраняют отступы: YAML-эмиттер может неверно задать отступ
// блочного скаляра, когда первая строка начинается с пробелов.
func (r Result) MarshalYAML() (any, error) {
	type result Result
	var node yaml.Node
	if err := node.Encode(result(r)); err != nil {
		return nil, fmt.Errorf("кодировать результат проверки: %w", err)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "tail" || node.Content[i].Value == "run" {
			node.Content[i+1].Style = yaml.DoubleQuotedStyle
		}
	}
	return &node, nil
}

type Run struct {
	Level     Level     `yaml:"level"`
	Tree      string    `yaml:"tree"`
	TreeAfter string    `yaml:"treeAfter"`
	State     State     `yaml:"state"`
	Started   time.Time `yaml:"started"`
	Finished  time.Time `yaml:"finished"`
	Checks    []Result  `yaml:"checks"`
}

// Execute прогоняет набор в dir — корне проекта внутри рабочей копии repo.
// Отменённый контекст прерывает прогон: результата нет, вызывающий ничего не
// записывает.
func Execute(ctx context.Context, repo vcs.Repo, dir string, level Level, set []Check) (Run, error) {
	tree, err := repo.Tree(ctx)
	if err != nil {
		return Run{}, fmt.Errorf(treeBeforeErr, err)
	}
	run := Run{Level: level, Tree: tree, Started: time.Now().UTC()}
	for _, c := range set {
		res := runCheck(ctx, dir, c)
		if ctx.Err() != nil {
			return Run{}, fmt.Errorf(interruptedErr, context.Cause(ctx))
		}
		run.Checks = append(run.Checks, res)
	}
	after, err := repo.Tree(ctx)
	if err != nil {
		return Run{}, fmt.Errorf(treeAfterErr, err)
	}
	run.TreeAfter = after
	run.Finished = time.Now().UTC()
	run.State = verdict(run)
	return run, nil
}

func verdict(run Run) State {
	if run.TreeAfter != run.Tree {
		return StateInvalid
	}
	for _, res := range run.Checks {
		if res.State != StatePassed {
			return StateFailed
		}
	}
	return StatePassed
}

func runCheck(ctx context.Context, dir string, c Check) Result {
	res := Result{Name: c.Name, Run: c.Run}
	started := time.Now()
	got, err := execgroup.Execute(ctx, execgroup.Request{
		Path: shell, Args: []string{shellFlag, c.Run}, Dir: dir, Timeout: c.Timeout,
	})
	if err != nil {
		res.State = StateError
		res.Tail = notStarted
		res.Duration = time.Since(started)
		return res
	}
	res.Duration, res.Tail = got.Duration, got.Tail
	res.Exited, res.Exit = got.Exited, got.Exit
	res.State = State(got.State)
	return res
}
