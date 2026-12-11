package agents

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

//go:embed pi.tmpl
var piSource string

//go:embed extension.tmpl
var extensionSource string

// Общая часть формирует вызов sdd и одинаково обрабатывает ошибки в обоих расширениях.
func extensionTemplate(name, events string) *template.Template {
	t := template.Must(template.New(name).Parse(extensionSource))
	parsed := template.Must(t.Parse(events))
	return parsed
}

var piExtension = extensionTemplate("pi", piSource)

type PiExecutor struct {
	// Путь к sdd нужен обработчику, который запускается вне нашего процесса.
	SDD string
}

func (p PiExecutor) Preflight(ctx context.Context) error {
	return extensionPreflight(ctx, Pi, p.SDD, "0.84.2")
}

func extensionPreflight(ctx context.Context, id ID, sdd, expected string) error {
	if !filepath.IsAbs(sdd) {
		return fmt.Errorf("для расширения %s нужен абсолютный путь к sdd", id)
	}
	exe, err := exec.LookPath(string(id))
	if err != nil {
		return fmt.Errorf("найти %s: %w", id, err)
	}
	version, err := execgroup.Execute(ctx, execgroup.Request{
		Path: exe, Args: []string{"--version"}, Timeout: 10 * time.Second,
	})
	if err != nil {
		return fmt.Errorf("прочитать версию %s: %w", id, err)
	}
	if version.State != execgroup.Passed || strings.TrimSpace(version.Tail) != expected {
		return fmt.Errorf("совместимость расширения %s проверена для версии %s", id, expected)
	}
	return nil
}

func (p PiExecutor) Launch(ctx context.Context, req Request) (Result, error) {
	extension, err := p.writeExtension(req)
	if err != nil {
		return Result{}, err
	}
	args := piArgs(extension, req.Model)
	res, err := launchExtensionAgent(ctx, Pi, args, req)
	return res, err
}

func piArgs(extension, model string) []string {
	args := []string{
		"--print", "--mode", "json", "--no-session", "--no-extensions", "--no-approve", "-e", extension,
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	return args
}

func (p PiExecutor) writeExtension(req Request) (string, error) {
	name, err := writeExtension(Pi, p.SDD, req, piExtension)
	return name, err
}

func writeExtension(id ID, sdd string, req Request, source *template.Template) (string, error) {
	if !filepath.IsAbs(sdd) || !filepath.IsAbs(req.RuntimeDir) || !filepath.IsAbs(req.ContextFile) {
		return "", fmt.Errorf("неверные пути служебных файлов %s", id)
	}
	invocation, err := json.Marshal([]string{sdd, "guard", req.guardFlag(), "--context", req.ContextFile})
	if err != nil {
		return "", fmt.Errorf("собрать аргументы проверки действий %s: %w", id, err)
	}
	var script bytes.Buffer
	if err = source.Execute(&script, string(invocation)); err != nil {
		return "", fmt.Errorf("составить расширение %s: %w", id, err)
	}
	f, err := os.CreateTemp(req.RuntimeDir, "sdd-"+string(id)+"-*.ts")
	if err != nil {
		return "", fmt.Errorf("создать расширение %s: %w", id, err)
	}
	defer f.Close()
	if _, err = f.Write(script.Bytes()); err != nil {
		return "", fmt.Errorf("записать расширение %s: %w", id, err)
	}
	name := f.Name()
	return name, nil
}
