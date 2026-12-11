package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/djapy/spec-delivery/internal/agents/fake"
)

func main() {
	var scenarioFile string
	var childMS int
	flag.StringVar(&scenarioFile, "scenario", "", "файл проверочного сценария")
	flag.IntVar(&childMS, "child-ms", 0, "время жизни проверочного потомка")
	flag.Parse()
	if childMS > 0 {
		time.Sleep(time.Duration(childMS) * time.Millisecond)
		return
	}
	code, err := run(scenarioFile)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(code)
}

func run(file string) (int, error) {
	data, err := os.ReadFile(file) //nolint:gosec // пользователь передаёт путь к проверочному сценарию
	if err != nil {
		return 0, fmt.Errorf("прочитать проверочный сценарий: %w", err)
	}
	var scenario fake.Scenario
	if err = json.Unmarshal(data, &scenario); err != nil {
		return 0, fmt.Errorf("разобрать проверочный сценарий: %w", err)
	}
	code, err := fake.Run(context.Background(), scenario, os.Stdout)
	if err != nil {
		return 0, fmt.Errorf("выполнить проверочный сценарий: %w", err)
	}
	return code, nil
}
