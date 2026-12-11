package chains

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs"
)

type Service struct {
	root        string
	ws          gate.Workspace
	executorFor func(agents.ID) agents.Executor
}

func Open(ctx context.Context, root string, executorFor func(agents.ID) agents.Executor) (Service, error) {
	ws, err := gate.Open(ctx, root)
	if err != nil {
		return Service{}, fmt.Errorf("открыть состояние проекта: %w", err)
	}
	return Service{root: root, ws: ws, executorFor: executorFor}, nil
}

func (s Service) Root() string {
	return s.ws.Root()
}

func (s Service) Prepare(ctx context.Context, addr Address, settings Settings) (Prepared, error) {
	prepared, err := Prepare(ctx, s.root, addr)
	if err != nil {
		return Prepared{}, err
	}
	if verifyErr := s.verify(ctx, prepared, settings); verifyErr != nil {
		return Prepared{}, verifyErr
	}
	return prepared, nil
}

func (s Service) Start(ctx context.Context, prepared Prepared, settings Settings) (Record, error) {
	record := newRecord(prepared, settings)
	run := session{service: s, record: record, repo: prepared.Repo, key: chainKey(record.Prefix, record.Address)}
	unlock, err := run.lock()
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	if startErr := run.startLocal(); startErr != nil {
		return Record{}, startErr
	}
	err = run.execute(ctx)
	return run.record, err
}

func (s Service) Resume(ctx context.Context, id string) (Record, error) {
	return s.withSession(ctx, id, func(run *session) error {
		return run.execute(ctx)
	})
}

func (s Service) Decide(ctx context.Context, id, change string, rollback bool) (Record, error) {
	return s.withSession(ctx, id, func(run *session) error {
		return run.decide(ctx, change, rollback)
	})
}

func (s Service) withSession(ctx context.Context, id string, action func(*session) error) (Record, error) {
	record, err := Read(s.ws, id)
	if err != nil {
		return Record{}, err
	}
	run := session{service: s, record: record, key: chainKey(record.Prefix, record.Address)}
	unlock, err := run.lock()
	if err != nil {
		return record, err
	}
	defer unlock()
	run.record, err = Read(s.ws, id)
	if err != nil {
		return Record{}, err
	}
	projectDir := filepath.Join(s.Root(), filepath.FromSlash(run.record.Prefix))
	run.service.ws, err = gate.Open(ctx, projectDir)
	if err != nil {
		return run.record, fmt.Errorf("открыть основание цепочки: %w", err)
	}
	run.repo, err = vcs.Open(ctx, s.Root())
	if err != nil {
		return run.record, fmt.Errorf("открыть Git для продолжения: %w", err)
	}
	err = action(&run)
	return run.record, err
}

type session struct {
	service Service
	record  Record
	repo    vcs.Repo
	wt      gate.ExecutionProject
	key     string
}

func chainKey(prefix string, addr Address) string {
	data := []byte(prefix + "\x00" + addr.String())
	digest := sha256.Sum256(data)
	return fmt.Sprintf("%x", digest)
}

func (r *session) lock() (func(), error) {
	unlock, err := r.service.ws.ChainRunLock(r.key)
	if errors.Is(err, gate.ErrBusy) {
		return nil, Exit{Code: CodeClaimLost, Reason: "цепочка уже выполняется"}
	}
	if err != nil {
		return nil, fmt.Errorf("заблокировать исполнение цепочки: %w", err)
	}
	return unlock, nil
}

func (r *session) startLocal() error {
	id, err := r.service.ws.ChainClaim(r.key)
	if err != nil {
		return fmt.Errorf("прочитать закрепление цепочки: %w", err)
	}
	if id != "" {
		return Exit{Code: CodeClaimLost, Reason: "цепочка закреплена за исполнением " + id}
	}
	if saveErr := r.save(); saveErr != nil {
		return saveErr
	}
	if err = r.service.ws.SaveChainClaim(r.key, r.record.ID); err != nil {
		return fmt.Errorf("сохранить закрепление цепочки: %w", err)
	}
	return nil
}

func (r *session) save() error {
	if err := r.service.ws.SaveChainExecution(r.record.ID, r.record); err != nil {
		return fmt.Errorf("сохранить исполнение цепочки: %w", err)
	}
	return nil
}

func (r *session) checkClaim() error {
	id, err := r.service.ws.ChainClaim(r.key)
	if err != nil {
		return fmt.Errorf("сверить локальное закрепление: %w", err)
	}
	if id != r.record.ID {
		return Exit{Code: CodeClaimLost, Reason: "закрепление цепочки не принадлежит этому исполнению"}
	}
	return nil
}

func (r *session) execute(ctx context.Context) error {
	if err := r.openRun(ctx); err != nil {
		return r.stop(ctx, err)
	}
	for r.record.Cursor < len(r.record.Links) {
		if err := r.runLink(ctx); err != nil {
			return r.stop(ctx, err)
		}
	}
	if r.record.State != Complete {
		r.record.State, r.record.Phase, r.record.Code = Pending, PhaseEnd, CodePending
	}
	r.record.Reason = ""
	if err := r.save(); err != nil {
		return err
	}
	if r.record.Code == CodePending {
		return Exit{Code: CodePending, Reason: "результаты цепочки ждут приёмки"}
	}
	return nil
}

func (r *session) openRun(ctx context.Context) error {
	if err := r.openWorkspace(ctx); err != nil {
		return err
	}
	if err := r.recoverStep(ctx); err != nil {
		return err
	}
	return r.verifyHead(ctx)
}

func (r *session) openWorkspace(ctx context.Context) error {
	if err := r.checkClaim(); err != nil {
		return err
	}
	if r.record.Head == "" {
		if err := r.reserve(ctx); err != nil {
			return err
		}
	}
	wt, err := r.service.ws.ChainWorktree(ctx, r.key, r.record.Head)
	if err != nil {
		return fmt.Errorf("подготовить текущую копию цепочки: %w", err)
	}
	r.wt = wt
	if r.record.Transition != nil {
		if err := r.finishTransition(ctx); err != nil {
			return err
		}
	}
	return r.recoverReport(ctx)
}

func (r *session) verifyHead(ctx context.Context) error {
	if err := r.verifyOwnership(ctx); err != nil {
		return err
	}
	tree, err := r.wt.Repo.Tree(ctx)
	if err != nil {
		return fmt.Errorf("сверить файлы цепочки: %w", err)
	}
	if tree != r.record.Tree {
		return errors.New("рабочая копия расходится с сохранённым деревом")
	}
	return nil
}

func (r *session) verifyOwnership(ctx context.Context) error {
	head, err := r.localHead(ctx)
	if err != nil {
		return fmt.Errorf("сверить локальную ветку: %w", err)
	}
	if head != r.record.Head {
		return vcs.ErrHeadMovedByChain
	}
	if indexErr := r.wt.Repo.CheckChainIndex(ctx, head); indexErr != nil {
		return fmt.Errorf("сверить рабочую копию: %w", indexErr)
	}
	if r.record.Coordination == Origin {
		tip, err := r.repo.RemoteChain(ctx, vcs.ChainBranch(r.key))
		if err != nil {
			return fmt.Errorf("сверить общее закрепление: %w", err)
		}
		if tip != r.record.Head {
			return Exit{Code: CodeClaimLost, Reason: "ветка в origin ушла от сохранённого состояния"}
		}
	}
	return nil
}

func (r *session) localHead(ctx context.Context) (string, error) {
	branch := vcs.ChainBranch(r.key)
	attached, err := r.wt.Repo.OnBranch(ctx, branch)
	if err != nil {
		return "", fmt.Errorf("сверить выбранную ветку: %w", err)
	}
	if !attached {
		return "", vcs.ErrHeadMovedByChain
	}
	head, err := r.wt.Repo.RefTip(ctx, branch)
	if err != nil {
		return "", fmt.Errorf("прочитать коммит цепочки: %w", err)
	}
	return head, nil
}
