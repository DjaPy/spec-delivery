package vcs

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const chainBranchPrefix = "sdd-chains-v2/"

func (r Repo) ChainBranch(key string) string {
	return branchRefs + chainBranchPrefix + r.projectKey + pathSep + key
}

func (r Repo) ChainWorktree(ctx context.Context, key, dir, head string) (Repo, error) {
	if !ValidHash(r.projectKey) || !ValidHash(key) {
		return Repo{}, errors.New("неверная область или ключ рабочей копии цепочки")
	}
	if !ValidHash(head) {
		return Repo{}, errors.New("неверный коммит рабочей копии цепочки")
	}
	ref := r.ChainBranch(key)
	if _, err := r.output(ctx, nil, cmdCheckRefFormat, ref); err != nil {
		return Repo{}, fmt.Errorf("сверить имя ветки цепочки: %w", err)
	}
	trees, err := r.worktrees(ctx)
	if err != nil {
		return Repo{}, err
	}
	for _, tree := range trees {
		if samePath(tree.path, dir) {
			return r.checkedChainWorktree(ctx, ref, dir)
		}
		if tree.branch == ref {
			return Repo{}, ErrBranchBusy
		}
	}
	current, err := r.RefTip(ctx, ref)
	if err != nil {
		return Repo{}, err
	}
	name := strings.TrimPrefix(ref, branchRefs)
	var args []string
	switch current {
	case "":
		args = []string{CmdWorktree, cmdAdd, flagQuiet, flagBranch, name, flagPathspecs, dir, head}
	case head:
		args = []string{CmdWorktree, cmdAdd, flagQuiet, flagPathspecs, dir, name}
	default:
		return Repo{}, ErrHeadMovedByChain
	}
	if _, err = r.output(ctx, nil, args...); err != nil {
		return Repo{}, fmt.Errorf("создать рабочую копию цепочки: %w", err)
	}
	return r.checkedChainWorktree(ctx, ref, dir)
}

var ErrHeadMovedByChain = errors.New("ветка цепочки расходится с записью выполнения")

func (r Repo) checkedChainWorktree(ctx context.Context, ref, dir string) (Repo, error) {
	wt, err := r.Worktree(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	onBranch, err := wt.OnBranch(ctx, ref)
	if err != nil {
		return Repo{}, err
	}
	if !onBranch {
		return Repo{}, ErrHeadMovedByChain
	}
	return wt, nil
}

func (r Repo) RefTip(ctx context.Context, ref string) (string, error) {
	if err := r.requireDirectRef(ctx, ref); err != nil {
		return "", err
	}
	refs, err := r.Refs(ctx, ref)
	if err != nil {
		return "", err
	}
	hash := refs[ref]
	if hash == "" {
		return "", nil
	}
	return r.ResolveCommit(ctx, hash)
}

func (r Repo) NewCommit(ctx context.Context, parent, tree, message string) (string, error) {
	return r.NewCommitAt(ctx, parent, tree, message, time.Time{})
}

func (r Repo) NewCommitAt(ctx context.Context, parent, tree, message string, at time.Time) (string, error) {
	if !ValidHash(parent) || !ValidHash(tree) {
		return "", errors.New("неверный родитель или дерево коммита")
	}
	env := snapshotIdentity
	if !at.IsZero() {
		when := at.UTC().Format(time.RFC3339)
		env = append(append([]string{}, env...), "GIT_AUTHOR_DATE="+when, "GIT_COMMITTER_DATE="+when)
	}
	out, err := r.output(ctx, env, cmdCommitTree, flagNoGPGSign,
		flagParent, parent, flagMessage, message, flagEndOfOptions, tree)
	if err != nil {
		return "", fmt.Errorf("создать коммит цепочки: %w", err)
	}
	commit := strings.TrimSpace(string(out))
	return commit, nil
}

// FileCommit prepares a transition commit without modifying the worktree files or the index.
func (r Repo) FileCommit(ctx context.Context, parent, file string, data []byte, message string) (string, error) {
	var tree string
	err := r.withIndex(ctx, func(env []string) error {
		if _, err := r.output(ctx, env, cmdReadTree, parent); err != nil {
			return fmt.Errorf("прочитать родительское дерево: %w", err)
		}
		out, err := r.outputIn(ctx, nil, data, cmdHashObject, flagWrite, flagStdin)
		if err != nil {
			return fmt.Errorf("сохранить содержимое плана: %w", err)
		}
		hash := strings.TrimSpace(string(out))
		input := fmt.Appendf(nil, "100644 %s\t%s\x00", hash, file)
		if _, err = r.outputIn(ctx, env, input, "update-index", flagZ, "--index-info"); err != nil {
			return fmt.Errorf("подготовить дерево журнала: %w", err)
		}
		out, err = r.output(ctx, env, cmdWriteTree)
		if err != nil {
			return fmt.Errorf("сохранить дерево журнала: %w", err)
		}
		tree = strings.TrimSpace(string(out))
		return nil
	})
	if err != nil {
		return "", err
	}
	return r.NewCommit(ctx, parent, tree, message)
}

func (r Repo) AdvanceChain(ctx context.Context, ref, before, after string) error {
	if !ValidHash(before) || !ValidHash(after) {
		return errors.New("неверный хеш перехода цепочки")
	}
	if err := r.updateDirectRef(ctx, ref, after, before); err != nil {
		return fmt.Errorf("продвинуть ветку цепочки: %w", err)
	}
	return r.AlignIndex(ctx, after)
}

func (r Repo) CheckChainIndex(ctx context.Context, commits ...string) error {
	out, err := r.output(ctx, nil, cmdWriteTree)
	if err != nil {
		return fmt.Errorf("прочитать индекс рабочей копии цепочки: %w", err)
	}
	index := strings.TrimSpace(string(out))
	for _, commit := range commits {
		tree, treeErr := r.CommitTree(ctx, commit)
		if treeErr != nil {
			return fmt.Errorf("сверить индекс рабочей копии цепочки: %w", treeErr)
		}
		if index == tree {
			return nil
		}
	}
	return errors.New("индекс рабочей копии цепочки содержит посторонние изменения")
}

func (r Repo) AlignIndex(ctx context.Context, commit string) error {
	if !ValidHash(commit) {
		return errors.New("неверный хеш для обновления индекса")
	}
	if _, err := r.output(ctx, nil, cmdReadTree, commit); err != nil {
		return fmt.Errorf("обновить индекс рабочей копии цепочки: %w", err)
	}
	return nil
}

func (r Repo) RemoteChain(ctx context.Context, ref string) (string, error) {
	out, err := r.output(ctx, nil, "ls-remote", "--refs", "--exit-code", "origin", ref)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 2 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("прочитать ветку цепочки в origin: %w", err)
	}
	parts := strings.Fields(string(out))
	if len(parts) != 2 || !ValidHash(parts[0]) || parts[1] != ref {
		return "", errors.New("неоднозначное состояние ветки цепочки в origin")
	}
	return parts[0], nil
}

func (r Repo) FetchChain(ctx context.Context, ref string) error {
	if _, err := r.output(ctx, nil, "fetch", "--no-tags", "--no-write-fetch-head",
		"--no-recurse-submodules", "origin", ref); err != nil {
		return fmt.Errorf("получить состояние цепочки из origin: %w", err)
	}
	return nil
}

// PublishChain uses an explicit expected ref state to guard against races when
// creating or updating the ref. It checks ancestry separately to prevent the
// transition from rewriting history.
func (r Repo) PublishChain(ctx context.Context, ref, before, after string) error {
	if !ValidHash(after) {
		return errors.New("неверный коммит публикации цепочки")
	}
	if before != "" {
		ancestor, err := r.IsAncestor(ctx, before, after)
		if err != nil {
			return err
		}
		if !ancestor {
			return errors.New("публикация цепочки должна сохранять историю")
		}
	}
	lease := "--force-with-lease=" + ref + ":" + before
	refspec := after + ":" + ref
	if _, err := r.output(ctx, nil, "push", "--porcelain", lease, "origin", refspec); err != nil {
		return fmt.Errorf("опубликовать состояние цепочки: %w", err)
	}
	return nil
}
