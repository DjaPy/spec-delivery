package cli

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/djapy/workflow-sdd/internal/cliout"
	"github.com/djapy/workflow-sdd/internal/gate"
	"github.com/djapy/workflow-sdd/internal/project"
	"github.com/djapy/workflow-sdd/internal/vcs"
)

const (
	commentArgs     = 4
	refineArgs      = 3
	maxListArgs     = 1
	commentTextFrom = 3
	textSep         = " "
)

var errBadPlace = errors.New("место комментария — <file>:<line>")

func newGateCmd() *cobra.Command {
	var (
		root   string
		asJSON bool
		reason string
	)

	cmd := &cobra.Command{
		Use:   "gate",
		Short: "Гейты шагов: обзор, комментарии и решение accept, refine или rollback",
	}
	list := &cobra.Command{
		Use:   "list [change]",
		Short: "Последние попытки шагов и их состояние",
		Args:  cobra.MaximumNArgs(maxListArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGateList(cmd, args, root, asJSON)
		},
	}
	show := &cobra.Command{
		Use:   "show <change> <step>",
		Short: "Текущая попытка шага: файлы, находки, комментарии и команда diff",
		Args:  cobra.ExactArgs(changeStepArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGateShow(cmd, args, root, asJSON)
		},
	}
	list.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)
	show.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)

	comment := &cobra.Command{
		Use:   "comment <change> <step> <file>:<line> <текст>",
		Short: "Комментарий к строке файла в гейте, который ждёт решения",
		Args:  cobra.MinimumNArgs(commentArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGateComment(cmd, args, root)
		},
	}
	refine := &cobra.Command{
		Use:   "refine <doc|code|both> <change> <step>",
		Short: "Вернуть worktree к pre и передать вид правки и комментарии следующей попытке",
		Args:  cobra.ExactArgs(refineArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGateRefine(cmd, args, root)
		},
	}
	accept := &cobra.Command{
		Use:   "accept <change> <step>",
		Short: "Принять шаг: worktree как есть, запись в report.md",
		Args:  cobra.ExactArgs(changeStepArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("reason") &&
				(strings.TrimSpace(reason) == "" || strings.ContainsAny(reason, "\r\n")) {
				return exitf(CodeUsage, "причина должна быть непустой строкой")
			}
			return runDecisionReason(cmd, args, root, gate.StateAccepted, "", strings.TrimSpace(reason))
		},
	}
	accept.Flags().StringVar(&reason, "reason", "", "причина принятия шага")
	rollback := &cobra.Command{
		Use:   "rollback <change> <step>",
		Short: "Откатить шаг: worktree возвращается к pre",
		Args:  cobra.ExactArgs(changeStepArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDecision(cmd, args, root, gate.StateRolledBack, "")
		},
	}
	cmd.AddCommand(list, show, comment, refine, accept, rollback)
	cmd.PersistentFlags().StringVar(&root, flagRoot, "", usageRoot)
	return cmd
}

func runDecision(cmd *cobra.Command, args []string, root string, state gate.State, kind gate.Refine) error {
	return runDecisionReason(cmd, args, root, state, kind, "")
}

func runDecisionReason(
	cmd *cobra.Command,
	args []string,
	root string,
	state gate.State,
	kind gate.Refine,
	reason string,
) error {
	ctx := cmd.Context()
	ws, err := openGate(ctx, root, args)
	if err != nil {
		return err
	}
	view, err := ws.DecideWithReason(ctx, args[0], args[1], state, kind, reason)
	if err != nil {
		return gateExit(err)
	}
	if err := cliout.Decided(cmd.OutOrStdout(), view); err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func runGateList(cmd *cobra.Command, args []string, root string, asJSON bool) error {
	ctx := cmd.Context()
	ws, err := openGate(ctx, root, args)
	if err != nil {
		return err
	}
	views, err := ws.List(ctx, args)
	if err != nil {
		return gateExit(err)
	}
	out := cmd.OutOrStdout()
	if asJSON {
		err = cliout.GateJSON(out, ws.Root(), views)
	} else {
		err = cliout.GateList(out, views)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func runGateShow(cmd *cobra.Command, args []string, root string, asJSON bool) error {
	ctx := cmd.Context()
	ws, err := openGate(ctx, root, args)
	if err != nil {
		return err
	}
	view, err := ws.Show(ctx, args[0], args[1])
	if err != nil {
		return gateExit(err)
	}
	out := cmd.OutOrStdout()
	if asJSON {
		views := []gate.View{view}
		err = cliout.GateJSON(out, ws.Root(), views)
	} else {
		err = cliout.GateShow(out, view)
	}
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func runGateComment(cmd *cobra.Command, args []string, root string) error {
	place, err := parsePlace(args[2])
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	ws, err := openGate(ctx, root, args)
	if err != nil {
		return err
	}
	text := strings.Join(args[commentTextFrom:], textSep)
	view, err := ws.Comment(ctx, args[0], args[1], place.File, place.Line, text)
	if err != nil {
		return gateExit(err)
	}
	if err := cliout.Commented(cmd.OutOrStdout(), view); err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	return nil
}

func runGateRefine(cmd *cobra.Command, args []string, root string) error {
	kind, err := gate.ParseRefine(args[0])
	if err != nil {
		return gateExit(err)
	}
	target := args[1:]
	return runDecision(cmd, target, root, gate.StateRefined, kind)
}

// Change проверяется по корню проекта, как в status и lint; состояние гейтов
// берётся из основного дерева, даже если корень найден внутри worktree.
func openGate(ctx context.Context, root string, args []string) (gate.Workspace, error) {
	resolved, err := resolveRoot(root)
	if err != nil {
		shown := printable(err)
		return gate.Workspace{}, shown
	}
	if len(args) > 0 {
		names := args[:1]
		if _, selectErr := selectChanges(resolved, names); selectErr != nil {
			shown := printable(selectErr)
			return gate.Workspace{}, shown
		}
	}
	ws, err := gate.Open(ctx, resolved)
	if err != nil {
		exitErr := gateExit(err)
		return gate.Workspace{}, exitErr
	}
	return ws, nil
}

func parsePlace(place string) (gate.Comment, error) {
	at := strings.LastIndex(place, gate.PlaceSep)
	if at <= 0 {
		return gate.Comment{}, ExitError{Code: CodeUsage, Err: errBadPlace}
	}
	line, err := strconv.Atoi(place[at+1:])
	if err != nil {
		return gate.Comment{}, ExitError{Code: CodeUsage, Err: errBadPlace}
	}
	comment := gate.Comment{File: place[:at], Line: line}
	return comment, nil
}

// Текст ошибки несёт имена файлов из worktree и stderr git: управляющие
// символы в нём сменили бы в терминале заголовок окна или цвет.
type printableError struct{ err error }

func (e printableError) Error() string {
	text := e.err.Error()
	return cliout.OneLine(text)
}

func (e printableError) Unwrap() error { return e.err }

func printable(err error) error {
	exitErr, ok := errors.AsType[ExitError](err)
	if !ok {
		return printableError{err: err}
	}
	exitErr.Err = printableError{err: exitErr.Err}
	return exitErr
}

// Код выхода — по типу ошибки: предусловия шага и гейта отличаются от сбоя git
// и окружения, которые получают IO_ERROR.
func gateExit(err error) error {
	shown := printableError{err: err}
	code := gateCode(err)
	return ExitError{Code: code, Err: shown}
}

func gateCode(err error) int {
	switch {
	case isType[gate.PendingError](err):
		return CodeGatePending
	case isType[gate.PreflightError](err), isType[vcs.PreflightError](err),
		isType[vcs.DivergedError](err), isType[vcs.RulesChangedError](err), isType[vcs.BlockedError](err):
		return CodePreflight
	case isType[gate.NotFoundError](err), isType[gate.NoAttemptsError](err):
		return CodeNotFound
	case isType[gate.UsageError](err):
		return CodeUsage
	case isType[project.ReadError](err):
		return CodeReadError
	default:
		return CodeIOError
	}
}

func isType[T error](err error) bool {
	_, ok := errors.AsType[T](err)
	return ok
}
