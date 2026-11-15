package checks

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/djapy/workflow-sdd/internal/vcs"
)

const (
	shell     = "sh"
	shellFlag = "-c"

	killGrace = 5 * time.Second
	drainWait = time.Second

	tailBytes = 8 << 10
	tailLines = 50
	lineSep   = "\n"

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
	proc, err := start(dir, c.Run)
	if err != nil {
		res.State = StateError
		res.Tail = notStarted
		res.Duration = time.Since(started)
		return res
	}
	timedOut := proc.wait(ctx, c.Timeout)
	res.Duration = time.Since(started)
	res.Tail = proc.out.String()

	ps := proc.cmd.ProcessState
	switch {
	case timedOut:
		res.State = StateTimeout
	case ps == nil:
		res.State = StateError
	case ps.Exited():
		res.Exited = true
		res.Exit = ps.ExitCode()
		res.State = StateFailed
		if res.Exit == 0 {
			res.State = StatePassed
		}
	default:
		res.State = StateFailed
	}
	return res
}

type process struct {
	cmd    *exec.Cmd
	out    *tail
	reader *os.File
	done   chan struct{}
	copied chan struct{}
}

// Вывод идёт в свой пайп, а не в буфер exec: так Wait возвращается, как только
// выйдет sh, даже если фоновый потомок держит пайп открытым.
func start(dir, run string) (*process, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("пайп вывода: %w", err)
	}
	cmd := exec.Command(shell, shellFlag, run) //nolint:gosec // команда проверки из sdd.yaml проекта
	cmd.Dir = dir
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("запустить проверку: %w", err)
	}

	p := &process{cmd: cmd, out: &tail{}, reader: r, done: make(chan struct{}), copied: make(chan struct{})}
	go func() {
		_, _ = io.Copy(p.out, r)
		close(p.copied)
	}()
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// После выхода sh группа всё равно добивается: оставшийся потомок поменял бы
// дерево уже после того, как снят SHA «после».
func (p *process) wait(ctx context.Context, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	timedOut := false
	select {
	case <-p.done:
	case <-timer.C:
		timedOut = true
		p.stop()
	case <-ctx.Done():
		p.stop()
	}
	p.signal(syscall.SIGKILL)

	select {
	case <-p.copied:
	case <-time.After(drainWait):
		_ = p.reader.Close()
		<-p.copied
	}
	_ = p.reader.Close()
	return timedOut
}

func (p *process) stop() {
	p.signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(killGrace):
		p.signal(syscall.SIGKILL)
		<-p.done
	}
}

// Ошибка — обычно ESRCH: группы уже нет.
func (p *process) signal(sig syscall.Signal) {
	_ = syscall.Kill(-p.cmd.Process.Pid, sig)
}

// tail держит последние байты вывода; пишет в него одна горутина копирования,
// а читается он после её завершения.
type tail struct{ buf []byte }

func (t *tail) Write(b []byte) (int, error) {
	t.buf = append(t.buf, b...)
	if len(t.buf) > 2*tailBytes {
		kept := t.buf[len(t.buf)-tailBytes:]
		t.buf = append([]byte(nil), kept...)
	}
	return len(b), nil
}

func (t *tail) String() string {
	b := t.buf
	if len(b) > tailBytes {
		b = b[len(b)-tailBytes:]
	}
	text := strings.TrimRight(string(b), lineSep)
	lines := strings.Split(text, lineSep)
	if len(lines) > tailLines {
		lines = lines[len(lines)-tailLines:]
	}
	joined := strings.Join(lines, lineSep)
	valid := strings.ToValidUTF8(joined, "")
	return valid
}
