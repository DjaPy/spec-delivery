package chains

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func reservedSession(t *testing.T, root string, addr Address) session {
	t.Helper()
	prepared, err := Prepare(t.Context(), root, addr)
	require.NoError(t, err)
	service, err := Open(t.Context(), root, nil)
	require.NoError(t, err)
	settings := Settings{Agent: agents.Pi, Timeout: time.Second}
	record := newRecord(prepared, settings)
	run := session{service: service, record: record, repo: prepared.Repo, key: chainKey(prepared.Prefix, addr)}
	return run
}

func TestChainLocalLockAcrossProcesses(t *testing.T) {
	addr := Address{Feature: "mail", Name: "locked"}
	const childRoot = "SDD_CHAIN_TEST_LOCK_ROOT"
	if root := os.Getenv(childRoot); root != "" {
		ws, err := gate.Open(t.Context(), root)
		require.NoError(t, err)
		_, err = ws.ChainRunLock(chainKey("", addr))
		require.ErrorIs(t, err, gate.ErrBusy)
		return
	}
	root := vcstest.Init(t, chainFixture(addr))
	first := reservedSession(t, root, addr)
	unlock, err := first.lock()
	require.NoError(t, err)
	require.NoError(t, first.startLocal())
	binary, err := os.Executable()
	require.NoError(t, err)
	command := exec.CommandContext(
		t.Context(),
		binary,
		"-test.run",
		"^TestChainLocalLockAcrossProcesses$",
	) //nolint:gosec // test binary
	command.Env = append(os.Environ(), childRoot+"="+root)
	out, err := command.CombinedOutput()
	unlock()
	require.NoError(t, err, "%s", out)

	second := reservedSession(t, root, addr)
	secondUnlock, err := second.lock()
	require.NoError(t, err)
	defer secondUnlock()
	err = second.startLocal()
	lost, ok := errors.AsType[Exit](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, CodeClaimLost, lost.Code)
	assert.Contains(t, lost.Reason, first.record.ID)
}

func TestChainOriginHasOneWinnerAndReconciles(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	files := chainFixture(addr)
	files[addr.Path()] = strings.Replace(files[addr.Path()], "Claim: free", "Coordination: origin\nClaim: free", 1)
	root := vcstest.Init(t, files)
	remote := vcstest.TempDir(t)
	vcstest.Git(t, remote, "init", "--bare", "--initial-branch=main", "--quiet")
	vcstest.Git(t, root, "remote", "add", "origin", remote)
	vcstest.Git(t, root, "push", "--quiet", "origin", "main")
	second := filepath.Join(vcstest.TempDir(t), "second")
	vcstest.Git(t, root, "clone", "--quiet", remote, second)

	a, b := reservedSession(t, root, addr), reservedSession(t, second, addr)
	for _, run := range []*session{&a, &b} {
		unlock, err := run.lock()
		require.NoError(t, err)
		t.Cleanup(unlock)
		require.NoError(t, run.startLocal())
		require.NoError(t, run.prepareClaim(t.Context()))
		assert.Empty(t, run.record.ClaimFrom)
	}

	// Both clones push an update with the same expected ref state.
	type attempt struct {
		run *session
		err error
	}
	results := make(chan attempt, 2)
	ref := vcs.ChainBranch(a.key)
	for _, candidate := range []*session{&a, &b} {
		go func() {
			err := candidate.repo.PublishChain(t.Context(), ref, candidate.record.ClaimFrom, candidate.record.ClaimTo)
			results <- attempt{run: candidate, err: err}
		}()
	}
	win, lose := <-results, <-results
	if win.err != nil {
		win, lose = lose, win
	}
	require.NoError(t, win.err)
	require.Error(t, lose.err)
	err := lose.run.publish(t.Context(), lose.run.record.ClaimFrom, lose.run.record.ClaimTo)
	lost, ok := errors.AsType[Exit](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, CodeClaimLost, lost.Code)

	// The winner has saved only its intent, as if the push response were lost.
	require.NoError(t, win.run.openRun(t.Context()))
	assert.Equal(t, win.run.record.ClaimTo, win.run.record.Head)
	assert.Equal(t, win.run.record.Head, vcstest.Git(t, remote, "rev-parse", ref))
	tree := win.run.record.Tree
	next, err := win.run.repo.NewCommit(t.Context(), win.run.record.Head, tree, "сторонний переход")
	require.NoError(t, err)
	require.NoError(t, win.run.repo.PublishChain(t.Context(), ref, win.run.record.Head, next))
	err = win.run.openRun(t.Context())
	lost, ok = errors.AsType[Exit](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, CodeClaimLost, lost.Code)
	after, err := win.run.wt.Repo.Tree(t.Context())
	require.NoError(t, err)
	assert.Equal(t, tree, after)
	assert.Empty(t, vcstest.Git(t, root, "status", "--porcelain"))
}

func TestChainOriginUnreadableStopsBeforeWorktree(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	files := chainFixture(addr)
	files[addr.Path()] = strings.Replace(files[addr.Path()], "Claim: free", "Coordination: origin\nClaim: free", 1)
	root := vcstest.Init(t, files)
	run := reservedSession(t, root, addr)
	unlock, err := run.lock()
	require.NoError(t, err)
	defer unlock()
	require.NoError(t, run.startLocal())

	err = run.execute(t.Context())
	stopped, ok := errors.AsType[Exit](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, CodeBlocked, stopped.Code)
	assert.Contains(t, stopped.Reason, "origin")
	assert.NoDirExists(t, filepath.Join(root, ".sdd", "wt"))
	got, err := Read(run.service.ws, run.record.ID)
	require.NoError(t, err)
	assert.Equal(t, Blocked, got.State)
	assert.Equal(t, CodeBlocked, got.Code)
}

func TestChainRestoresSavedResultAfterJournalFailure(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	root := vcstest.Init(t, chainFixture(addr))
	run := reservedSession(t, root, addr)
	unlock, err := run.lock()
	require.NoError(t, err)
	defer unlock()
	require.NoError(t, run.startLocal())
	require.NoError(t, run.openRun(t.Context()))
	link := &run.record.Links[0]
	require.NoError(t, run.openLink(t.Context(), link))
	vcstest.Write(t, run.wt.Dir, map[string]string{"index.txt": "индекс\n"})
	require.NoError(t, run.capture(t.Context()))

	before := run.record
	before.Links = slices.Clone(run.record.Links)
	result, err := run.repo.NewCommit(t.Context(), before.Head, before.Tree, "sdd: тестовый результат")
	require.NoError(t, err)
	event := journalEvent{Run: before.ID, Change: link.Change, Attempt: link.Attempt, Event: eventReady, Commit: result}
	step := transition{Event: eventReady, Index: 0, Result: result}
	require.NoError(t, run.queueTransition(t.Context(), step, result, Active, "none", []journalEvent{event}))
	after := run.record
	require.Equal(t, 1, after.Cursor)
	// The Git ref has already advanced, but the saved intent is still on disk
	// as it was before the operation completed.
	step.To, step.Tree = after.Head, after.Tree
	run.record = before
	run.record.Transition, run.record.Phase = &step, PhasePublish
	require.NoError(t, run.save())
	saved, err := Read(run.service.ws, before.ID)
	require.NoError(t, err)
	run.record = saved
	require.NoError(t, run.openRun(t.Context()))
	assert.Equal(t, after.Head, run.record.Head)
	assert.Equal(t, result, run.record.Links[0].Commit)
	assert.Equal(t, 1, run.record.Cursor)
	assert.Nil(t, run.record.Transition)
	data, err := run.repo.ReadRegular(t.Context(), after.Head, addr.Path())
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), event.String()))
}

func TestChainRecoversReportWrittenBeforeSavingJournal(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	root := vcstest.Init(t, chainFixture(addr))
	run := reservedSession(t, root, addr)
	unlock, err := run.lock()
	require.NoError(t, err)
	defer unlock()
	require.NoError(t, run.startLocal())
	require.NoError(t, run.openRun(t.Context()))
	require.NoError(t, run.openLink(t.Context(), &run.record.Links[0]))

	const file = "openspec/changes/index/report.md"
	data := []byte("# Отчёт\n")
	snapshot, err := run.repo.NewCommit(t.Context(), run.record.Head, run.record.Tree, "снимок до отчёта")
	require.NoError(t, err)
	commit, err := run.repo.FileCommit(t.Context(), snapshot, file, data, "ожидаемый отчёт")
	require.NoError(t, err)
	tree, err := run.repo.CommitTree(t.Context(), commit)
	require.NoError(t, err)
	run.record.Report = &reportIntent{Commit: commit, Tree: tree}
	require.NoError(t, run.save())
	require.NoError(t, gate.WriteChainArtifact(run.wt.Dir, file, data))

	run.record, err = Read(run.service.ws, run.record.ID)
	require.NoError(t, err)
	require.NoError(t, run.openRun(t.Context()))
	assert.Nil(t, run.record.Report)
	assert.Equal(t, tree, run.record.Tree)
}

func TestChainPromotesSavedCheckedTree(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	root := vcstest.Init(t, chainFixture(addr))
	run := reservedSession(t, root, addr)
	unlock, err := run.lock()
	require.NoError(t, err)
	defer unlock()
	require.NoError(t, run.startLocal())
	require.NoError(t, run.openRun(t.Context()))
	require.NoError(t, run.openLink(t.Context(), &run.record.Links[0]))
	vcstest.Write(t, run.wt.Dir, map[string]string{"index.txt": "готовый индекс\n"})
	require.NoError(t, run.capture(t.Context()))

	link := &run.record.Links[0]
	link.ReadyAt = time.Date(2026, time.November, 26, 12, 0, 0, 0, time.UTC)
	link.ReadyTree = run.record.Tree
	require.NoError(t, run.save())
	expected, err := run.repo.NewCommitAt(
		t.Context(),
		run.record.Head,
		link.ReadyTree,
		"sdd: результат index",
		link.ReadyAt,
	)
	require.NoError(t, err)

	run.record, err = Read(run.service.ws, run.record.ID)
	require.NoError(t, err)
	require.NoError(t, run.openRun(t.Context()))
	require.NoError(t, run.runLink(t.Context()))
	assert.Equal(t, 1, run.record.Cursor)
	assert.Equal(t, expected, run.record.Links[0].Commit)
}

func TestChainContinuesPartialRollback(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	root := vcstest.Init(t, chainFixture(addr))
	run := reservedSession(t, root, addr)
	unlock, err := run.lock()
	require.NoError(t, err)
	defer unlock()
	require.NoError(t, run.startLocal())
	require.NoError(t, run.openRun(t.Context()))
	require.NoError(t, run.openLink(t.Context(), &run.record.Links[0]))

	before := run.record.Head
	vcstest.Write(t, run.wt.Dir, map[string]string{"first.txt": "1\n", "second.txt": "2\n"})
	require.NoError(t, run.capture(t.Context()))
	post, err := run.repo.NewCommit(t.Context(), before, run.record.Tree, "снимок до отката")
	require.NoError(t, err)
	plan, data, err := run.planAt(t.Context(), before)
	require.NoError(t, err)
	event := journalEvent{Run: run.record.ID, Change: "index", Attempt: 1, Event: eventRollback, Commit: "none"}
	data = updatePlan(
		plan,
		data,
		Claim{State: Active, ID: run.record.ID},
		"возврат к звену index",
		[]journalEvent{event},
	)
	next, err := run.repo.FileCommit(t.Context(), before, addr.Path(), data, "журнал отката")
	require.NoError(t, err)
	tree, err := run.repo.CommitTree(t.Context(), next)
	require.NoError(t, err)
	run.record.Phase = PhasePublish
	run.record.Transition = &transition{
		Event: eventRollback, Index: 0, To: next, Tree: tree, Restore: before, Snapshot: post, Restoring: true,
	}
	require.NoError(t, run.save())
	require.NoError(t, os.Remove(filepath.Join(run.wt.Dir, "first.txt")))

	run.record, err = Read(run.service.ws, run.record.ID)
	require.NoError(t, err)
	require.NoError(t, run.openRun(t.Context()))
	assert.NoFileExists(t, filepath.Join(run.wt.Dir, "first.txt"))
	assert.NoFileExists(t, filepath.Join(run.wt.Dir, "second.txt"))
	assert.Equal(t, 2, run.record.Links[0].Attempt)
	assert.Nil(t, run.record.Transition)
}

func TestChainRejectsIndexOnlyChanges(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	root := vcstest.Init(t, chainFixture(addr))
	run := reservedSession(t, root, addr)
	unlock, err := run.lock()
	require.NoError(t, err)
	require.NoError(t, run.startLocal())
	require.NoError(t, run.openRun(t.Context()))
	unlock()

	const file = "manual.txt"
	vcstest.Write(t, run.wt.Dir, map[string]string{file: "ручное изменение\n"})
	vcstest.Git(t, run.wt.Dir, "add", file)
	require.NoError(t, os.Remove(filepath.Join(run.wt.Dir, file)))
	_, err = run.service.Resume(t.Context(), run.record.ID)
	require.ErrorContains(t, err, "индекс рабочей копии")
	assert.Equal(t, "ручное изменение", vcstest.Git(t, run.wt.Dir, "show", ":"+file))
}

func TestChainRejectsForeignWorktreeFilesOnResume(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-ui"}
	root := vcstest.Init(t, chainFixture(addr))
	run := reservedSession(t, root, addr)
	unlock, err := run.lock()
	require.NoError(t, err)
	require.NoError(t, run.startLocal())
	require.NoError(t, run.openRun(t.Context()))
	unlock()
	vcstest.Write(t, run.wt.Dir, map[string]string{"change.txt": "ручная правка\n"})
	_, err = run.service.Resume(t.Context(), run.record.ID)
	require.ErrorContains(t, err, "расходится")
	assert.FileExists(t, filepath.Join(run.wt.Dir, "change.txt"))
}
