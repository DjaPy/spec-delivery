package vcs

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

func (r Repo) ResolveCommit(ctx context.Context, rev string) (string, error) {
	hash, err := r.resolve(ctx, rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("найти коммит %q: %w", rev, err)
	}
	if !ValidHash(hash) {
		return "", fmt.Errorf("неверный хеш коммита %q", hash)
	}
	return hash, nil
}

func (r Repo) TreeNames(ctx context.Context, commit, dir, kind string) ([]string, error) {
	out, err := r.output(ctx, literalPaths, cmdLsTree, "--format=%(objectname) %(objecttype)",
		flagEndOfOptions, commit, flagPathspecs, dir)
	if err != nil {
		return nil, fmt.Errorf("найти каталог %s в коммите: %w", dir, err)
	}
	row := strings.Fields(string(out))
	if len(row) == 0 {
		return nil, nil
	}
	if len(row) != 2 || !ValidHash(row[0]) || row[1] != "tree" {
		return nil, fmt.Errorf("%s в коммите Git не каталог", dir)
	}
	out, err = r.output(ctx, nil, cmdLsTree, "--format=%(objecttype)%x09%(path)", flagZ, flagEndOfOptions, row[0])
	if err != nil {
		return nil, fmt.Errorf("прочитать каталог %s в коммите: %w", dir, err)
	}
	names := []string{}
	for _, line := range splitZ(out) {
		object, name, ok := strings.Cut(line, "\t")
		if ok && object == kind {
			names = append(names, name)
		}
	}
	return names, nil
}

func (r Repo) IsAncestor(ctx context.Context, ancestor, commit string) (bool, error) {
	if !ValidHash(ancestor) || !ValidHash(commit) {
		return false, errors.New("неверный хеш для сверки истории")
	}
	_, err := r.output(ctx, nil, "merge-base", "--is-ancestor", ancestor, commit)
	if failure, ok := errors.AsType[*exec.ExitError](err); ok && failure.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}
