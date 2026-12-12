package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"go.yaml.in/yaml/v3"

	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	chainStepsDir = "chain-steps"
	chainKind     = "chain"
)

var ErrNotChainExecution = errors.New("запись цепочки не найдена")

type chainScope struct {
	key         string
	run         string
	attempt     int
	commonState string
}

type ChainBase struct {
	Workspace Workspace
	Commit    string
}

func OpenChainBase(ctx context.Context, dir, revision string) (ChainBase, error) {
	ws, err := Open(ctx, dir)
	if err != nil {
		return ChainBase{}, err
	}
	base, err := ws.Checkout().ResolveCommit(ctx, revision)
	if err != nil {
		return ChainBase{}, fmt.Errorf("проверить исходный коммит: %w", err)
	}
	return ChainBase{Workspace: ws, Commit: base}, nil
}

func (w Workspace) ChainRepository() vcs.Repo {
	return w.repo
}

func (w Workspace) ChainBoundaryPrefix() string {
	return refPrefix + w.scope.Key + "/chain-boundaries/"
}

func (w Workspace) ChainRunLock(key string) (func(), error) {
	if !vcs.ValidHash(key) {
		return nil, errors.New("неверный ключ цепочки")
	}
	if err := w.ensureState(); err != nil {
		return nil, err
	}
	name := ".chain-" + key
	if err := w.checkDirs(gatesDir, changeDir(name)); err != nil {
		return nil, err
	}
	return w.lock(name)
}

func (w Workspace) ChainClaim(key string) (string, error) {
	if !vcs.ValidHash(key) {
		return "", errors.New("неверный ключ цепочки")
	}
	var id string
	file := filepath.Join("chains", key, "claim.yaml")
	if err := w.readYAML(file, &id); err != nil {
		return "", err
	}
	if id != "" && !executionID.MatchString(id) {
		return "", w.corrupt(file, errors.New("неверное закрепление цепочки"))
	}
	return id, nil
}

func (w Workspace) SaveChainClaim(key, id string) error {
	if !vcs.ValidHash(key) || !executionID.MatchString(id) {
		return errors.New("неверное закрепление цепочки")
	}
	file := filepath.Join("chains", key, "claim.yaml")
	return w.writeYAML(file, id)
}

func (w Workspace) ReadChainExecution(id string, value any) error {
	if !executionID.MatchString(id) {
		return ErrNotChainExecution
	}
	file := executionFile(id)
	var node yaml.Node
	err := w.readStateYAML(file, &node)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotChainExecution
	}
	if err != nil {
		return err
	}
	var header struct{ Kind string }
	if err = node.Decode(&header); err != nil {
		return w.corrupt(file, err)
	}
	if header.Kind != chainKind {
		return ErrNotChainExecution
	}
	if err = node.Decode(value); err != nil {
		return w.corrupt(file, err)
	}
	return nil
}

func (w Workspace) SaveChainExecution(id string, value any) error {
	if !executionID.MatchString(id) {
		return errors.New("неверный идентификатор цепочки")
	}
	if err := w.ensureState(); err != nil {
		return err
	}
	return w.writeYAML(executionFile(id), value)
}

func (w Workspace) ChainWorktree(ctx context.Context, key, head string) (ExecutionProject, error) {
	if !vcs.ValidHash(key) {
		return ExecutionProject{}, errors.New("неверный ключ цепочки")
	}
	if err := w.ensureState(); err != nil {
		return ExecutionProject{}, err
	}
	dir := filepath.Join(worktreeDir, ".chain-"+key)
	if err := w.checkDirs(worktreeDir, dir); err != nil {
		return ExecutionProject{}, err
	}
	wt := filepath.Join(w.state, dir)
	repo, err := w.repo.ChainWorktree(ctx, key, wt, head)
	if err != nil {
		return ExecutionProject{}, fmt.Errorf("открыть рабочую копию цепочки: %w", err)
	}
	return w.checkedProjectDirectory(repo)
}

func (w Workspace) ChainLink(key, id string, attempt int) (Workspace, error) {
	if !vcs.ValidHash(key) || !executionID.MatchString(id) || attempt < 1 {
		return Workspace{}, errors.New("неверный адрес попытки цепочки")
	}
	parent := filepath.Join(chainStepsDir, id)
	rel := filepath.Join(parent, strconv.Itoa(attempt))
	if err := w.checkDirs(chainStepsDir, parent, rel); err != nil {
		return Workspace{}, err
	}
	root, err := w.requireState()
	if err != nil {
		return Workspace{}, fmt.Errorf("открыть хранилище попыток цепочки: %w", err)
	}
	defer root.Close()
	dir, err := openStatePath(root, rel, true)
	if err != nil {
		return Workspace{}, fmt.Errorf("открыть каталог попытки цепочки: %w", err)
	}
	_ = dir.Close()
	w.chain = &chainScope{key: key, run: id, attempt: attempt, commonState: w.state}
	w.state = filepath.Join(w.state, rel)
	return w, nil
}

func (w Workspace) checkedWorktree(ctx context.Context, name, required string) (vcs.Worktree, error) {
	if w.chain == nil {
		wt, err := w.repo.ChangeWorktree(ctx, name, w.worktreePath(name), required)
		if err != nil {
			return vcs.Worktree{}, fmt.Errorf("подготовить рабочую копию изменения: %w", err)
		}
		return wt, nil
	}
	project, err := w.executionProject(ctx, name)
	if err != nil {
		return vcs.Worktree{}, err
	}
	branch := w.repo.ChainBranch(w.chain.key)
	return vcs.Worktree{Path: project.Repo.Dir(), Branch: branch}, nil
}

func (w Workspace) snapshotPrefix() string {
	prefix := refPrefix + w.scope.Key + slash
	if w.chain == nil {
		return prefix
	}
	return prefix + "chains/" + w.chain.run + "/" + strconv.Itoa(w.chain.attempt) + "/"
}

func WriteChainArtifact(dir, file string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("открыть каталог цепочки: %w", err)
	}
	defer root.Close()
	if err = writeAtomic(root, filepath.FromSlash(file), data); err != nil {
		return fmt.Errorf("сохранить артефакт цепочки: %w", err)
	}
	return nil
}
