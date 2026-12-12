package vcs

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

type ObservedTree struct {
	Head   string
	Branch string
	Index  []byte
	Paths  []string
}

var observeEnv = []string{
	"GIT_OPTIONAL_LOCKS=0",
	"GIT_LITERAL_PATHSPECS=0", "GIT_GLOB_PATHSPECS=0", "GIT_NOGLOB_PATHSPECS=0", "GIT_ICASE_PATHSPECS=0",
}

// ObserveTree reads the index and lists paths without using status or diff,
// which can refresh the index or run filters. The observer reads file contents itself.
func (r Repo) ObserveTree(ctx context.Context) (ObservedTree, error) {
	head, err := r.observeOptional(ctx, CmdRevParse, flagVerify, flagQuiet, headRev)
	if err != nil {
		return ObservedTree{}, err
	}
	branch, err := r.observeOptional(ctx, cmdSymbolicRef, flagQuiet, headRev)
	if err != nil {
		return ObservedTree{}, err
	}
	index, err := r.output(ctx, observeEnv, CmdLsFiles, flagZ, "--stage", flagPathspecs, ".", ":(exclude,top).sdd")
	if err != nil {
		return ObservedTree{}, err
	}
	others, err := r.output(
		ctx, observeEnv, CmdLsFiles, flagZ, flagOthers, flagExcludeStd, flagPathspecs, ".", ":(exclude,top).sdd",
	)
	if err != nil {
		return ObservedTree{}, err
	}
	paths := splitZ(others)
	for _, entry := range splitZ(index) {
		_, file, ok := strings.Cut(entry, "\t")
		if !ok {
			return ObservedTree{}, fmt.Errorf("индекс Git: нет имени файла")
		}
		paths = append(paths, file)
	}
	return ObservedTree{Head: head, Branch: branch, Index: index, Paths: paths}, nil
}

func (r Repo) observeOptional(ctx context.Context, args ...string) (string, error) {
	out, err := r.output(ctx, observeEnv, args...)
	if missingOptionalValue(ctx, err) {
		return "", nil
	}
	return strings.TrimSpace(string(out)), err
}

// Use only for commands that define exit 1 as absent: valid config lookups,
// quiet HEAD verification and quiet symbolic-ref. Git tracing can write stderr.
func missingOptionalValue(ctx context.Context, err error) bool {
	exit, ok := errors.AsType[*exec.ExitError](err)
	return ok && exit.ExitCode() == 1 && ctx.Err() == nil
}
