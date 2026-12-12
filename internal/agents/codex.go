package agents

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

// CodexHookCommand stays the same across attempts because Codex records trust
// based on the command text. Only the launching sdd process sets the variables.
const CodexHookCommand = `if [ "${SDD_CODEX_RUN:-}" = 1 ]; then "$SDD_CODEX_BIN" guard --interactive --context "$SDD_CODEX_CONTEXT" --codex-hook || exit 2; fi`

const CodexChainHookCommand = `if [ "${SDD_CODEX_RUN:-}" = 1 ]; then "$SDD_CODEX_BIN" guard "${SDD_CODEX_GUARD:---interactive}" --context "$SDD_CODEX_CONTEXT" --codex-hook || exit 2; fi`

const codexHooksEnabled = "features.hooks=true"

type CodexExecutor struct {
	SDD  string
	Root string
}

func (c CodexExecutor) Preflight(ctx context.Context) error {
	if !filepath.IsAbs(c.SDD) || !filepath.IsAbs(c.Root) {
		return fmt.Errorf("для Codex нужны абсолютные пути к sdd и проекту")
	}
	err := ensureCodexHook(ctx, c.Root)
	return err
}

func (c CodexExecutor) PreflightAutonomous(ctx context.Context) error {
	if !filepath.IsAbs(c.SDD) || !filepath.IsAbs(c.Root) {
		return fmt.Errorf("для Codex нужны абсолютные пути к sdd и проекту")
	}
	return ensureCodexMode(ctx, c.Root, true)
}

func (c CodexExecutor) PreflightReview(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "sdd-review-")
	if err != nil {
		return fmt.Errorf("подготовить отдельный каталог проверки Codex: %w", err)
	}
	defer os.RemoveAll(dir)
	c.Root = dir
	return c.Preflight(ctx)
}

func (c CodexExecutor) Launch(ctx context.Context, req Request) (Result, error) {
	if !filepath.IsAbs(c.SDD) || !filepath.IsAbs(req.Dir) || !filepath.IsAbs(req.ContextFile) {
		return Result{}, fmt.Errorf("неверные пути запуска Codex")
	}
	// The new worktree may have different settings from the main worktree.
	if err := ensureCodexMode(ctx, req.Dir, req.Autonomous && !req.Review); err != nil {
		return Result{}, err
	}
	env := append(
		launchEnv(req.Review),
		"SDD_CODEX_RUN=1",
		"SDD_CODEX_BIN="+c.SDD,
		"SDD_CODEX_CONTEXT="+req.ContextFile,
		"SDD_CODEX_GUARD="+req.guardFlag(),
	)
	args := codexArgs(req.Dir, req.Model, req.Review)
	res, err := execgroup.Execute(ctx, execgroup.Request{
		Path: string(Codex), Args: args, Dir: req.Dir, Input: req.Prompt, Timeout: req.Timeout, Env: env,
	})
	if err != nil {
		return res, fmt.Errorf("запустить Codex: %w", err)
	}
	return res, nil
}

func codexArgs(dir, model string, review bool) []string {
	args := []string{"exec", "-c", codexHooksEnabled, "--json", "--ephemeral", "-C", dir}
	if review {
		args = append(args, "--skip-git-repo-check", "--sandbox", "workspace-write")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, "-")
	return args
}

func ensureCodexHook(ctx context.Context, dir string) error {
	return ensureCodexMode(ctx, dir, false)
}

func ensureCodexMode(ctx context.Context, dir string, autonomous bool) error {
	path, err := exec.LookPath(string(Codex))
	if err != nil {
		return fmt.Errorf("найти Codex: %w", err)
	}
	hooks, err := listCodexHooks(ctx, path, dir)
	if err != nil {
		return fmt.Errorf("подтвердить подключение проверки действий Codex: %w", err)
	}
	return verifyCodexHooks(hooks, autonomous)
}

func verifyCodexHooks(hooks []codexHook, autonomous bool) error {
	var disabled, untrusted, legacy, ready bool
	for _, hook := range hooks {
		command := hook.sddCommand()
		if command == "" {
			continue
		}
		if autonomous && command == CodexHookCommand {
			legacy = legacy || hook.Enabled
			continue
		}
		ready = ready || (hook.Enabled && hook.TrustStatus == "trusted")
		disabled = disabled || !hook.Enabled
		untrusted = untrusted || hook.Enabled
	}
	if legacy {
		return fmt.Errorf("для цепочки отключите прежний обработчик SDD и подтвердите обработчик с SDD_CODEX_GUARD")
	}
	if ready {
		return nil
	}
	if untrusted {
		return fmt.Errorf("обработчик SDD включён, но не подтверждён через /hooks")
	}
	if disabled {
		return fmt.Errorf("обработчик SDD выключен; включите его через /hooks")
	}
	if autonomous {
		return fmt.Errorf("для цепочки нужен подтверждённый обработчик SDD с переменной SDD_CODEX_GUARD")
	}
	return fmt.Errorf("для Codex нужен включённый обработчик SDD для всех действий, подтверждённый через /hooks")
}
