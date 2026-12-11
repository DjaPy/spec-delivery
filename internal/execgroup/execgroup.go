package execgroup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	killGrace = 5 * time.Second
	drainWait = time.Second
	tailBytes = 8 << 10
	tailLines = 50
)

type State string

const (
	Passed      State = "passed"
	Failed      State = "failed"
	Timeout     State = "timeout"
	Interrupted State = "interrupted"
)

type Request struct {
	Path    string
	Args    []string
	Dir     string
	Env     []string
	Input   string
	Timeout time.Duration
	Inspect io.Writer
}

type Result struct {
	State    State
	Exited   bool
	Exit     int
	Duration time.Duration
	Tail     string
}

func Execute(ctx context.Context, req Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("запуск отменён: %w", err)
	}
	if req.Timeout <= 0 {
		err := errors.New("ограничение времени должно быть положительным")
		return Result{}, err
	}
	started := time.Now()
	proc, err := start(req)
	if err != nil {
		return Result{}, err
	}
	state := proc.wait(ctx, req.Timeout)
	res := Result{State: state, Duration: time.Since(started), Tail: proc.out.String()}
	ps := proc.cmd.ProcessState
	if state == Timeout || state == Interrupted || ps == nil {
		return res, nil
	}
	res.Exited = ps.Exited()
	res.Exit = ps.ExitCode()
	res.State = Failed
	if res.Exited && res.Exit == 0 {
		res.State = Passed
	}
	return res, nil
}

type process struct {
	cmd    *exec.Cmd
	out    *tail
	reader *os.File
	input  *os.File
	done   chan struct{}
	copied chan struct{}
}

// Собственный пайп позволяет дождаться основного процесса, даже если его
// потомок продолжает держать стандартный вывод открытым.
func start(req Request) (*process, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("создать канал вывода: %w", err)
	}
	cmd := exec.Command(req.Path, req.Args...) //nolint:gosec // путь и аргументы задаёт вызывающий код, без оболочки
	cmd.Dir, cmd.Env = req.Dir, req.Env
	var input *os.File
	if req.Input != "" {
		reader, writer, inputErr := os.Pipe()
		if inputErr != nil {
			_ = r.Close()
			_ = w.Close()
			return nil, fmt.Errorf("создать канал задания: %w", inputErr)
		}
		defer reader.Close()
		cmd.Stdin, input = reader, writer
	}
	cmd.Stdout, cmd.Stderr = w, w
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		_ = r.Close()
		if input != nil {
			_ = input.Close()
		}
		return nil, fmt.Errorf("запустить процесс: %w", err)
	}
	p := &process{
		cmd:    cmd,
		out:    &tail{},
		reader: r,
		input:  input,
		done:   make(chan struct{}),
		copied: make(chan struct{}),
	}
	// Wait ждёт сам процесс. Запись задания не задерживает его, если ввод
	// держит открытым дочерний процесс, который ничего из него не читает.
	if input != nil {
		go func() {
			_, _ = input.WriteString(req.Input)
			_ = input.Close()
		}()
	}
	go func() {
		var output io.Writer = p.out
		if req.Inspect != nil {
			output = io.MultiWriter(output, req.Inspect)
		}
		_, _ = io.Copy(output, r)
		close(p.copied)
	}()
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *process) wait(ctx context.Context, timeout time.Duration) State {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	state := Passed
	select {
	case <-p.done:
	case <-timer.C:
		state = Timeout
		p.stop()
	case <-ctx.Done():
		state = Interrupted
		p.stop()
	}
	// Оставшийся потомок не должен менять дерево после завершения запуска.
	p.signal(syscall.SIGKILL)
	if p.input != nil {
		_ = p.input.Close()
	}
	select {
	case <-p.copied:
	case <-time.After(drainWait):
		_ = p.reader.Close()
		<-p.copied
	}
	_ = p.reader.Close()
	return state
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

func (p *process) signal(sig syscall.Signal) {
	_ = syscall.Kill(-p.cmd.Process.Pid, sig)
}

// Пишет одна горутина; чтение происходит после завершения копирования.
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
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > tailLines {
		lines = lines[len(lines)-tailLines:]
	}
	joined := strings.Join(lines, "\n")
	valid := strings.ToValidUTF8(joined, "")
	return valid
}
