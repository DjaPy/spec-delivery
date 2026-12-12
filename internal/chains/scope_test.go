package chains

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/execgroup"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestChainIsolationAcrossProjects(t *testing.T) {
	for _, mode := range []string{Local, Origin} {
		t.Run(mode, func(t *testing.T) {
			addr := Address{Feature: "mail", Name: "search"}
			paths := [2]string{"projects/left", "projects/right"}
			root := scopedChainFixture(t, addr, mode, paths)
			base := vcstest.Git(t, root, "rev-parse", "main")
			remote := ""
			if mode == Origin {
				remote = vcstest.TempDir(t)
				vcstest.Git(t, remote, "init", "--bare", "--initial-branch=main", "--quiet")
				vcstest.Git(t, root, "remote", "add", "origin", remote)
				vcstest.Git(t, root, "push", "--quiet", "origin", "main")
			}
			legacy := make([]string, 0, len(paths))
			for _, path := range paths {
				digest := sha256.Sum256([]byte(path + "/\x00" + addr.String()))
				ref := fmt.Sprintf("refs/heads/chains/%x", digest)
				vcstest.Git(t, root, "update-ref", ref, base)
				if remote != "" {
					vcstest.Git(t, remote, "update-ref", ref, base)
				}
				legacy = append(legacy, ref)
			}

			settings := Settings{Agent: agents.Pi, Timeout: 10 * time.Second}
			leftExecutor := &scopedChainExecutor{block: true}
			left, blocked := startScopedChain(t, root, paths[0], addr, settings, leftExecutor, CodeBlocked)
			right, ready := startScopedChain(t, root, paths[1], addr, settings, &scopedChainExecutor{}, CodePending)
			require.Equal(t, 1, blocked.Cursor)
			require.Equal(t, 2, ready.Cursor)
			assert.NotEqual(t, blocked.ID, ready.ID)
			assert.NotEqual(t, blocked.Head, ready.Head)
			assert.Equal(t, base, blocked.Base)
			assert.Equal(t, base, ready.Base)
			assertScopedChainChecks(t, left, right, blocked, paths[0])
			assertScopedChainChecks(t, right, left, ready, paths[1])
			assertForeignChain(t, left, ready)
			assertForeignChain(t, right, blocked)

			leftExecutor.block = false
			own := finishScopedChain(t, left, blocked)
			rightAfter, err := Read(right.ws, ready.ID)
			require.NoError(t, err)
			assert.Equal(t, ready, rightAfter)
			for _, item := range []struct {
				service Service
				record  Record
			}{{left, own}, {right, ready}} {
				key := chainKey(addr)
				claim, claimErr := item.service.ws.ChainClaim(key)
				require.NoError(t, claimErr)
				assert.Equal(t, item.record.ID, claim)
				ref := item.service.ws.ChainRepository().ChainBranch(key)
				assert.Contains(t, ref, item.service.ws.Scope().Key)
				assert.Equal(t, item.record.Head, vcstest.Git(t, root, "rev-parse", ref))
				if remote != "" {
					assert.Equal(t, item.record.Head, vcstest.Git(t, remote, "rev-parse", ref))
				}
			}
			for _, ref := range legacy {
				assert.Equal(t, base, vcstest.Git(t, root, "rev-parse", ref))
				if remote != "" {
					assert.Equal(t, base, vcstest.Git(t, remote, "rev-parse", ref))
				}
			}
			assert.Empty(t, vcstest.Git(t, root, "status", "--porcelain"))
		})
	}
}

func scopedChainFixture(t *testing.T, addr Address, mode string, paths [2]string) string {
	t.Helper()
	files := map[string]string{}
	for _, prefix := range paths {
		for file, data := range chainFixture(addr) {
			files[prefix+"/"+file] = data
		}
		file := prefix + "/" + addr.Path()
		files[file] = strings.Replace(files[file], "Claim: free", "Coordination: "+mode+"\nClaim: free", 1)
		files[prefix+"/scope.txt"] = prefix + "\n"
		files[prefix+"/sdd.yaml"] = "checks:\n  fast:\n    - name: unit\n      run: 'cat scope.txt'\n" +
			"  full:\n    - name: all\n      run: 'cat scope.txt'\n"
	}
	return vcstest.Init(t, files)
}

func startScopedChain(
	t *testing.T, root, path string, addr Address, settings Settings, executor *scopedChainExecutor, code int,
) (Service, Record) {
	t.Helper()
	service, err := Open(t.Context(), filepath.Join(root, path), func(agents.ID) agents.Executor { return executor })
	require.NoError(t, err)
	prepared, err := service.Prepare(t.Context(), addr, settings)
	require.NoError(t, err)
	record, err := service.Start(t.Context(), prepared, settings)
	var exit Exit
	require.ErrorAs(t, err, &exit)
	require.Equal(t, code, exit.Code, "%v", err)
	return service, record
}

func assertScopedChainChecks(t *testing.T, own, other Service, record Record, projectPath string) {
	t.Helper()
	state := own.ws.Scope()
	assert.Equal(t, projectPath, state.ProjectPath)
	key := chainKey(record.Address)
	worktree := filepath.Join(state.StatePath(), "wt", ".chain-"+key)
	worktreeDir := filepath.Join(worktree, projectPath)
	reopened, err := gate.Open(t.Context(), worktreeDir)
	require.NoError(t, err)
	assert.Equal(t, state, reopened.Scope())
	_, err = gate.Open(t.Context(), filepath.Join(worktree, other.ws.Scope().ProjectPath))
	require.ErrorIs(t, err, gate.ErrProjectScope)
	saved, err := Read(reopened, record.ID)
	require.NoError(t, err)
	assert.Equal(t, record, saved)

	link := record.Links[0]
	require.NotEmpty(t, link.ReadyTree)
	outcome, err := reopened.ReadChecks(link.ReadyTree, checks.LevelFull)
	require.NoError(t, err)
	require.Len(t, outcome.Checks, 1)
	assert.Equal(t, checks.StatePassed, outcome.State)
	assert.Equal(t, projectPath, strings.TrimSpace(outcome.Checks[0].Tail))
	foreign, err := other.ws.Outcome(link.ReadyTree, checks.LevelFull)
	require.NoError(t, err)
	assert.Equal(t, checks.StateUnchecked, foreign)
}

func assertForeignChain(t *testing.T, service Service, foreign Record) {
	t.Helper()
	ctx := t.Context()
	_, err := Read(service.ws, foreign.ID)
	require.ErrorIs(t, err, gate.ErrNotChainExecution)
	_, err = service.Resume(ctx, foreign.ID)
	require.ErrorIs(t, err, gate.ErrNotChainExecution)
	_, err = service.Decide(ctx, foreign.ID, foreign.Links[0].Change, false)
	require.ErrorIs(t, err, gate.ErrNotChainExecution)
}

func finishScopedChain(t *testing.T, service Service, blocked Record) Record {
	t.Helper()
	ctx := t.Context()
	repo := service.ws.ChainRepository()
	boundaryPrefix := service.ws.ChainBoundaryPrefix() + blocked.ID + "/"
	boundaries, err := repo.Refs(ctx, boundaryPrefix)
	require.NoError(t, err)
	require.Len(t, boundaries, 4)
	legacyRef := "refs/sdd/chain-boundaries/" + blocked.ID + "/index/1/dirs"
	vcstest.Git(t, service.Root(), "update-ref", legacyRef, blocked.Base)

	state := service.ws.Scope()
	snapshotPrefix := "refs/sdd-v2/projects/" + state.Key + "/chains/" + blocked.ID + "/1/index/"
	snapshots, err := repo.Refs(ctx, snapshotPrefix)
	require.NoError(t, err)
	require.NotEmpty(t, snapshots)
	key := chainKey(blocked.Address)
	projectDir := filepath.Join(state.StatePath(), "wt", ".chain-"+key, state.ProjectPath)
	inside, err := Open(ctx, projectDir, service.executorFor)
	require.NoError(t, err)
	own, err := inside.Resume(ctx, blocked.ID)
	var exit Exit
	require.ErrorAs(t, err, &exit)
	require.Equal(t, CodePending, exit.Code, "%v", err)
	assert.Equal(t, blocked.Links[0], own.Links[0])
	own, err = service.Decide(ctx, own.ID, own.Links[0].Change, false)
	require.NoError(t, err)
	first := own.Links[0]
	assert.Equal(t, eventAccepted, first.Decision)
	own, err = service.Decide(ctx, own.ID, own.Links[1].Change, true)
	require.NoError(t, err)
	assert.Equal(t, first, own.Links[0])
	assert.Equal(t, 2, own.Links[1].Attempt)
	assert.Empty(t, own.Links[1].Commit)
	plan, err := repo.ReadRegular(ctx, own.Head, chainPrefix(service.ws.Scope())+own.Address.Path())
	require.NoError(t, err)
	assert.Contains(t, string(plan), " index 1 accepted "+first.Commit)
	assert.Contains(t, string(plan), " ui 1 rolled-back ")
	after, err := repo.Refs(ctx, boundaryPrefix)
	require.NoError(t, err)
	assert.Equal(t, boundaries, after)
	kept, err := repo.Refs(ctx, snapshotPrefix)
	require.NoError(t, err)
	assert.Equal(t, snapshots, kept)
	assert.Equal(t, blocked.Base, vcstest.Git(t, service.Root(), "rev-parse", legacyRef))
	return own
}

type scopedChainExecutor struct {
	block bool
}

func (*scopedChainExecutor) Preflight(context.Context) error { return nil }

func (f *scopedChainExecutor) Launch(_ context.Context, req agents.Request) (agents.Result, error) {
	passed := agents.Result{State: execgroup.Passed, Exited: true}
	if req.Review {
		result := `{"status":"complete","summary":"Проверено","covered":[7],"findings":[]}`
		if err := os.WriteFile(filepath.Join(req.Dir, "result.json"), []byte(result), 0o600); err != nil {
			return agents.Result{}, fmt.Errorf("записать результат ревью: %w", err)
		}
		return passed, nil
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(req.Prompt, `Изменение "`), `"`)
	if name != "index" && name != "ui" {
		return agents.Result{}, fmt.Errorf("неизвестное звено %q", name)
	}
	if f.block && name == "ui" {
		return agents.Result{State: execgroup.Failed, Exited: true, Exit: 1}, nil
	}
	file := filepath.Join(req.Dir, "openspec", "changes", name, "tasks.md")
	data, err := os.ReadFile(file)
	if err != nil {
		return agents.Result{}, fmt.Errorf("прочитать задания: %w", err)
	}
	tasks := strings.Replace(string(data), "[ ] 1.1", "[x] 1.1", 1)
	if err := os.WriteFile(file, []byte(tasks), 0o600); err != nil {
		return agents.Result{}, fmt.Errorf("отметить задания: %w", err)
	}
	if err := os.WriteFile(filepath.Join(req.Dir, name+".txt"), []byte(name+"\n"), 0o600); err != nil {
		return agents.Result{}, fmt.Errorf("сохранить результат: %w", err)
	}
	return passed, nil
}
