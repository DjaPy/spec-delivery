package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/execgroup"
)

type Scenario struct {
	Writes    map[string]string `json:"writes"`
	Exit      int               `json:"exit"`
	WaitMS    int               `json:"waitMs"`
	ChildMS   int               `json:"childMs"`
	KeepChild bool              `json:"keepChild"`
	PIDFile   string            `json:"pidFile"`
	Output    string            `json:"output"`
	Events    []json.RawMessage `json:"events"`
}

type Executor struct {
	Path     string
	Scenario string
}

func (f Executor) Preflight(_ context.Context) error {
	_, err := exec.LookPath(f.Path)
	if err != nil {
		return fmt.Errorf("проверочный исполнитель не найден: %w", err)
	}
	return nil
}

func (f Executor) Launch(ctx context.Context, req agents.Request) (agents.Result, error) {
	res, err := execgroup.Execute(ctx, execgroup.Request{
		Path: f.Path, Args: []string{"--scenario", f.Scenario}, Dir: req.Dir,
		Input: req.Prompt, Timeout: req.Timeout,
	})
	if err != nil {
		return res, fmt.Errorf("запустить проверочного исполнителя: %w", err)
	}
	return res, nil
}

func Run(ctx context.Context, scenario Scenario, out io.Writer) (int, error) {
	if err := writeFiles(scenario.Writes); err != nil {
		return 0, err
	}
	for _, event := range scenario.Events {
		if _, err := fmt.Fprintln(out, string(event)); err != nil {
			return 0, fmt.Errorf("вывести событие: %w", err)
		}
	}
	if _, err := fmt.Fprint(out, scenario.Output); err != nil {
		return 0, fmt.Errorf("вывести результат: %w", err)
	}
	if err := child(scenario); err != nil {
		return 0, err
	}
	if scenario.WaitMS > 0 {
		timer := time.NewTimer(time.Duration(scenario.WaitMS) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return 0, fmt.Errorf("проверочный исполнитель остановлен: %w", context.Cause(ctx))
		}
	}
	return scenario.Exit, nil
}

func writeFiles(files map[string]string) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return fmt.Errorf("открыть рабочую копию: %w", err)
	}
	defer root.Close()
	for name, content := range files {
		if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return fmt.Errorf("создать каталог сценария: %w", err)
		}
		if err := root.WriteFile(name, []byte(content), 0o644); err != nil {
			return fmt.Errorf("записать файл сценария: %w", err)
		}
	}
	return nil
}

func child(s Scenario) error {
	if s.ChildMS <= 0 {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("найти проверочную программу: %w", err)
	}
	//nolint:gosec // The child runs the same test executable.
	cmd := exec.Command(self, "--child-ms", strconv.Itoa(s.ChildMS))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("запустить проверочного потомка: %w", err)
	}
	if s.PIDFile != "" {
		data := []byte(strconv.Itoa(cmd.Process.Pid))
		if err := os.WriteFile(s.PIDFile, data, 0o600); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("записать номер проверочного процесса: %w", err)
		}
	}
	if s.KeepChild {
		if err := cmd.Process.Release(); err != nil {
			return fmt.Errorf("освободить проверочного потомка: %w", err)
		}
		return nil
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("дождаться проверочного потомка: %w", err)
	}
	return nil
}
