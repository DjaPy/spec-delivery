package vcs

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

var ErrSymbolicRef = PreflightError{"символьная ссылка Git вместо прямой ссылки"}

func (r Repo) symbolicTarget(ctx context.Context, ref string) (string, error) {
	out, err := r.output(ctx, nil, cmdSymbolicRef, flagQuiet, flagNoRecurse, flagEndOfOptions, ref)
	if err != nil {
		gitErr, ok := errors.AsType[Error](err)
		exit, exited := errors.AsType[*exec.ExitError](err)
		if ok && exited && exit.ExitCode() == 1 && gitErr.Stderr == empty {
			return empty, nil
		}
		return empty, fmt.Errorf("сверить тип ссылки %s: %w", ref, err)
	}
	return strings.TrimSuffix(string(out), lineSep), nil
}

// Unlike the ref iterator, symbolic-ref also detects a dangling alias.
func (r Repo) requireDirectRef(ctx context.Context, ref string) error {
	target, err := r.symbolicTarget(ctx, ref)
	if err != nil {
		return err
	}
	if target != empty {
		return fmt.Errorf("%w: %s", ErrSymbolicRef, ref)
	}
	return nil
}

// A separate type check does not protect the target from a concurrent alias change.
func (r Repo) updateDirectRef(ctx context.Context, ref, value string, expected ...string) error {
	if err := r.requireDirectRef(ctx, ref); err != nil {
		return err
	}
	args := append([]string{CmdUpdateRef, flagNoDeref, flagPathspecs, ref, value}, expected...)
	_, err := r.output(ctx, nil, args...)
	return err
}
