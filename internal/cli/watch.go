package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/spf13/cobra"

	"github.com/djapy/spec-delivery/internal/observe"
)

func newWatchCmd() *cobra.Command {
	var root string
	var asJSON bool

	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Наблюдать за сохранённым состоянием проекта",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runWatch(cmd, root, asJSON)
		},
	}
	cmd.Flags().StringVar(&root, flagRoot, "", usageRoot)
	cmd.Flags().BoolVar(&asJSON, flagJSON, false, usageJSON)
	return cmd
}

func runWatch(cmd *cobra.Command, root string, asJSON bool) error {
	resolved, err := resolveRoot(root)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	stdout, err := inheritStream(out, os.Stdout)
	if err != nil {
		return ExitError{Code: CodeIOError, Err: err}
	}
	defer stdout.cleanup()
	if stdout.File != nil {
		out = stdout.File
	}
	obs := observe.New(resolved)
	if err := obs.Baseline(cmd.Context()); err != nil {
		if cmd.Context().Err() != nil {
			return nil
		}
		return gateExit(err)
	}
	logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
	return watchProject(cmd.Context(), obs, out, asJSON, logger)
}

func watchProject(
	parent context.Context,
	obs *observe.Observer,
	out io.Writer,
	asJSON bool,
	logger *slog.Logger,
) error {
	ctx, cancel := context.WithCancelCause(parent)
	closed := make(chan struct{})
	context.AfterFunc(ctx, func() {
		defer close(closed)
		closeCommandStream(out)
	})
	defer func() {
		cancel(nil)
		<-closed
	}()

	initial := observe.Event{Method: "state/changed", Params: observe.StateChanged{Initial: true}}
	if err := writeWatchEvent(out, initial, asJSON); err != nil {
		cancel(err)
	}
	service := obs.Service(func(_ context.Context, events []observe.Event) error {
		for _, e := range events {
			if err := writeWatchEvent(out, e, asJSON); err != nil {
				cancel(err)
				break
			}
		}
		return nil
	}, logger)
	if err := service.Start(ctx); err != nil {
		cancel(err)
	}
	if cause := context.Cause(ctx); parent.Err() == nil && cause != nil {
		return ExitError{Code: CodeIOError, Err: cause}
	}
	return nil
}

func writeWatchEvent(w io.Writer, e observe.Event, asJSON bool) error {
	if asJSON {
		doc := struct {
			Schema int    `json:"schema"`
			Method string `json:"method"`
			Params any    `json:"params"`
		}{Schema: 1, Method: e.Method, Params: e.Params}
		data, err := json.Marshal(doc)
		if err != nil {
			return fmt.Errorf("записать событие: %w", err)
		}
		if _, err := w.Write(append(data, '\n')); err != nil {
			return fmt.Errorf("записать событие: %w", err)
		}
		return nil
	}
	if _, err := fmt.Fprintln(w, watchText(e)); err != nil {
		return fmt.Errorf("записать событие: %w", err)
	}
	return nil
}

func watchText(e observe.Event) string {
	switch p := e.Params.(type) {
	case observe.StateChanged:
		if p.Initial {
			return "наблюдение начато"
		}
		return "состояние изменилось"
	case observe.GatePending:
		return fmt.Sprintf("гейт %s %s: попытка %d, post %s", p.Change, p.Step, p.Attempt, p.Post)
	case observe.RunProgress:
		return fmt.Sprintf("прогон %s (%s): %s, этап %s", p.ID, p.Kind, p.State, p.Phase)
	default:
		return e.Method
	}
}
