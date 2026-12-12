package gate_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestProjectScopeAcrossWorktrees(t *testing.T) {
	main := vcstest.Init(t, map[string]string{
		"openspec/.keep":                   "",
		"projects/feed/openspec/.keep":     "",
		"projects/messages/openspec/.keep": "",
	})
	linked := filepath.Join(vcstest.TempDir(t), "linked")
	vcstest.Git(t, main, "worktree", "add", "--quiet", "--detach", linked)
	root, err := gate.Open(t.Context(), main)
	require.NoError(t, err)
	feed, err := gate.Open(t.Context(), filepath.Join(main, "projects", "feed"))
	require.NoError(t, err)
	messages, err := gate.Open(t.Context(), filepath.Join(linked, "projects", "messages"))
	require.NoError(t, err)
	require.Equal(t, ".", root.Scope().ProjectPath)
	require.Equal(t, "projects/feed", feed.Scope().ProjectPath)
	require.Equal(t, "projects/messages", messages.Scope().ProjectPath)
	require.Equal(t, main, messages.Scope().RepoRoot)
	require.NotEqual(t, root.Scope().Key, feed.Scope().Key)
	require.NotEqual(t, feed.Scope().Key, messages.Scope().Key)

	state := messages.Scope().StatePath()
	vcstest.Write(t, state, map[string]string{"project-path": "projects/messages\n"})
	managed := filepath.Join(state, "wt", "search")
	require.NoError(t, os.MkdirAll(filepath.Dir(managed), 0o700))
	branch := "sdd-v2/change/" + messages.Scope().Key + "/search"
	vcstest.Git(t, main, "worktree", "add", "--quiet", "-b", branch, managed)
	for _, tree := range []string{main, linked, managed} {
		got, scopeErr := gate.Open(t.Context(), filepath.Join(tree, "projects", "messages"))
		require.NoError(t, scopeErr)
		require.Equal(t, messages.Scope(), got.Scope())
	}
	_, err = gate.Open(t.Context(), filepath.Join(managed, "projects", "feed"))
	require.ErrorIs(t, err, gate.ErrProjectScope)
}

func TestScopedWorktreeRejectsForeignBranchBeforeStartAndFinal(t *testing.T) {
	const name = "search"
	const projectPath = "projects/messages"
	main := vcstest.Init(t, map[string]string{
		projectPath + "/openspec/changes/search/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
	})
	workspace, err := gate.Open(t.Context(), filepath.Join(main, projectPath))
	require.NoError(t, err)
	legacy := "refs/heads/change/search"
	vcstest.Git(t, main, "update-ref", legacy, "HEAD")
	base := vcstest.Git(t, main, "rev-parse", "HEAD")
	state := workspace.Scope().StatePath()
	vcstest.Write(t, state, map[string]string{"project-path": projectPath + "\n"})
	wt := filepath.Join(state, "wt", name)
	require.NoError(t, os.MkdirAll(filepath.Dir(wt), 0o700))
	vcstest.Git(t, main, "worktree", "add", "--quiet", wt, "change/search")

	_, err = workspace.Start(t.Context(), name, "1")
	require.ErrorIs(t, err, vcs.ErrWrongWorktreeBranch)
	err = workspace.WithExecution(t.Context(), name, func(execution gate.Execution) error {
		_, inspectErr := execution.Inspect(t.Context())
		require.ErrorIs(t, inspectErr, vcs.ErrWrongWorktreeBranch)
		_, projectErr := execution.FinalProject(t.Context())
		require.ErrorIs(t, projectErr, vcs.ErrWrongWorktreeBranch)
		return nil
	})
	require.NoError(t, err)
	_, err = gate.Open(t.Context(), filepath.Join(wt, projectPath))
	require.ErrorIs(t, err, gate.ErrHeadMoved)

	views, err := workspace.List(t.Context(), []string{name})
	require.NoError(t, err)
	require.Empty(t, views)
	prefix := "refs/sdd-v2/projects/" + workspace.Scope().Key
	require.Empty(t, vcstest.Git(t, main, "for-each-ref", prefix))
	require.Equal(t, base, vcstest.Git(t, main, "rev-parse", legacy))
	require.Equal(t, legacy, vcstest.Git(t, wt, "symbolic-ref", "HEAD"))
}

func TestScopedStateSeparatesChangesAndLegacy(t *testing.T) {
	tasks := "## 1. Шаг\n\n- [ ] 1.1 задача\n"
	main := vcstest.Init(t, map[string]string{
		"projects/messages/openspec/changes/search/tasks.md": tasks,
		"projects/feed/openspec/changes/search/tasks.md":     tasks,
		"libs/shared.txt": "исходник\n",
	})
	legacy := ".sdd/gates/search/1/gate.yaml"
	vcstest.Write(t, main, map[string]string{legacy: "старое состояние RC\n"})
	vcstest.Write(t, main, map[string]string{".sdd/.gitignore": "*\n"})
	vcstest.Git(t, main, "branch", "change/search")
	base := vcstest.Git(t, main, "rev-parse", "HEAD")
	messages, err := gate.Open(t.Context(), filepath.Join(main, "projects", "messages"))
	require.NoError(t, err)
	feed, err := gate.Open(t.Context(), filepath.Join(main, "projects", "feed"))
	require.NoError(t, err)
	seed := vcstest.Git(t, main, "rev-parse", "HEAD^{tree}")
	projectBase := vcstest.Git(t, main, "commit-tree", seed, "-p", base, "-m", "База messages")
	vcstest.Git(t, main, "branch", "sdd-v2/change/"+messages.Scope().Key+"/search", projectBase)
	m, f := startBothScopedChanges(t, messages, feed)
	require.NotEqual(t, m.Worktree, f.Worktree)
	require.Equal(t, projectBase, vcstest.Git(t, m.Worktree, "rev-parse", "HEAD"))
	require.Equal(t, base, vcstest.Git(t, f.Worktree, "rev-parse", "HEAD"))
	requireScopedReopens(t, main, m)
	require.Equal(t, base, vcstest.Git(t, main, "rev-parse", "change/search"))
	for _, workspace := range []gate.Workspace{messages, feed} {
		scope := workspace.Scope()
		marker, readErr := os.ReadFile(filepath.Join(scope.StatePath(), "project-path"))
		require.NoError(t, readErr)
		require.Equal(t, scope.ProjectPath+"\n", string(marker))
		ref := "refs/sdd-v2/projects/" + scope.Key + "/search/1/1/pre"
		require.NotEmpty(t, vcstest.Git(t, main, "rev-parse", ref))
		require.NotEmpty(t, vcstest.Git(t, main, "rev-parse", "sdd-v2/change/"+scope.Key+"/search"))
	}
	vcstest.Write(t, m.Worktree, map[string]string{
		"libs/shared.txt":        "правка библиотеки\n",
		"projects/feed/note.txt": "правка соседа\n",
	})
	done, err := messages.Finish(t.Context(), "search", "1")
	require.NoError(t, err)
	require.Equal(t, gate.StatePending, done.Attempt.State)
	require.Len(t, done.Files, 2)
	paths := []string{done.Files[0].Path, done.Files[1].Path}
	require.ElementsMatch(t, []string{"libs/shared.txt", "projects/feed/note.txt"}, paths)
	peer, err := feed.Show(t.Context(), "search", "1")
	require.NoError(t, err)
	require.Equal(t, gate.StateRunning, peer.Attempt.State)
	legacyData, err := os.ReadFile(filepath.Join(main, legacy))
	require.NoError(t, err)
	require.Equal(t, "старое состояние RC\n", string(legacyData))
	require.Empty(t, vcstest.Git(t, main, "status", "--porcelain"))
}

func requireScopedReopens(t *testing.T, main string, expected gate.View) {
	t.Helper()
	linked := filepath.Join(vcstest.TempDir(t), "linked")
	vcstest.Git(t, main, "worktree", "add", "--quiet", "--detach", linked)
	for _, checkout := range []string{main, linked, expected.Worktree} {
		ws, err := gate.Open(t.Context(), filepath.Join(checkout, "projects", "messages"))
		require.NoError(t, err)
		view, err := ws.Show(t.Context(), "search", "1")
		require.NoError(t, err)
		require.Equal(t, expected.Worktree, view.Worktree)
		require.Equal(t, expected.Attempt.Number, view.Attempt.Number)
		require.Equal(t, expected.Attempt.State, view.Attempt.State)
		require.Equal(t, expected.Attempt.Pre, view.Attempt.Pre)
	}
}

func startBothScopedChanges(t *testing.T, messages, feed gate.Workspace) (m, f gate.View) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := messages.WithExecution(ctx, "search", func(exec gate.Execution) error {
		var startErr error
		m, startErr = exec.Start(ctx, "1")
		require.NoError(t, startErr)
		_, busy := messages.Start(ctx, "search", "1")
		require.ErrorIs(t, busy, gate.ErrBusy)
		f, startErr = feed.Start(ctx, "search", "1")
		require.NoError(t, startErr)
		return nil
	})
	require.NoError(t, err)
	return m, f
}

func TestScopedStateRejectsWrongMarker(t *testing.T) {
	main := vcstest.Init(t, map[string]string{"openspec/.keep": ""})
	ws, err := gate.Open(t.Context(), main)
	require.NoError(t, err)
	vcstest.Write(t, ws.Scope().StatePath(), map[string]string{"project-path": "projects/other\n"})

	_, err = gate.Open(t.Context(), main)

	require.ErrorIs(t, err, gate.ErrProjectScope)
}

func TestScopedStateRejectsAliasToAnotherProject(t *testing.T) {
	main := vcstest.Init(t, map[string]string{
		"openspec/.keep":               "",
		"projects/demo/openspec/.keep": "",
	})
	ws, err := gate.Open(t.Context(), main)
	require.NoError(t, err)
	side, err := gate.Open(t.Context(), filepath.Join(main, "projects", "demo"))
	require.NoError(t, err)
	vcstest.Write(t, side.Scope().StatePath(), map[string]string{"project-path": "projects/demo\n"})
	require.NoError(t, os.Symlink(side.Scope().StatePath(), ws.Scope().StatePath()))

	_, err = gate.Open(t.Context(), main)

	require.ErrorIs(t, err, gate.ErrStateLink)
}

func TestScopedWorktreeRejectsForgedGitAssociation(t *testing.T) {
	main := vcstest.Init(t, map[string]string{"openspec/.keep": ""})
	workspace, err := gate.Open(t.Context(), main)
	require.NoError(t, err)
	wt := filepath.Join(main, gate.StateDir, "projects-v2", workspace.Scope().Key, "wt", "search")
	require.NoError(t, os.MkdirAll(filepath.Dir(wt), 0o700))
	vcstest.Git(t, main, "worktree", "add", "--quiet", "--detach", wt)
	other := vcstest.Init(t, map[string]string{"openspec/.keep": ""})
	vcstest.Write(t, wt, map[string]string{".git": "gitdir: " + filepath.Join(other, ".git") + "\n"})

	_, err = gate.Open(t.Context(), wt)

	require.ErrorIs(t, err, vcs.ErrSwappedGit)
}

func TestScopedWorktreeRejectsForeignCommonDir(t *testing.T) {
	const name = "search"
	tasks := "openspec/changes/search/tasks.md"
	main := vcstest.Init(t, map[string]string{tasks: "## 1. Шаг\n\n- [ ] 1.1 задача\n"})
	workspace, err := gate.Open(t.Context(), main)
	require.NoError(t, err)
	view, err := workspace.Start(t.Context(), name, "1")
	require.NoError(t, err)
	admin := vcstest.Git(t, view.Worktree, "rev-parse", "--absolute-git-dir")
	branch := vcstest.Git(t, view.Worktree, "symbolic-ref", "HEAD")
	foreign := vcstest.Init(t, map[string]string{"foreign.txt": "чужое дерево\n"})
	vcstest.Git(t, foreign, "update-ref", branch, "HEAD")
	common := filepath.Join(foreign, ".git")
	require.NoError(t, os.WriteFile(filepath.Join(admin, "commondir"), []byte(common+"\n"), 0o600))
	require.Equal(t, common, vcstest.Git(t, view.Worktree, "rev-parse", "--git-common-dir"))

	_, err = gate.Open(t.Context(), view.Worktree)

	require.ErrorIs(t, err, vcs.ErrSwappedGit)
}

func TestProjectScopeRejectsCrossCheckoutAlias(t *testing.T) {
	main := vcstest.Init(t, map[string]string{"projects/messages/openspec/.keep": ""})
	linked := filepath.Join(vcstest.TempDir(t), "linked")
	vcstest.Git(t, main, "worktree", "add", "--quiet", "--detach", linked)
	project := filepath.Join(main, "projects", "messages")
	want, err := gate.Open(t.Context(), project)
	require.NoError(t, err)

	localAlias := filepath.Join(main, "alias")
	require.NoError(t, os.Symlink(project, localAlias))
	alias, err := gate.Open(t.Context(), localAlias)
	require.NoError(t, err)
	require.Equal(t, want.Scope(), alias.Scope())

	other := vcstest.Init(t, map[string]string{"openspec/.keep": ""})
	for _, target := range []struct {
		name, path string
	}{
		{name: "other-worktree", path: filepath.Join(linked, "projects", "messages")},
		{name: "other-repository", path: other},
	} {
		t.Run(target.name, func(t *testing.T) {
			cross := filepath.Join(main, target.name)
			require.NoError(t, os.Symlink(target.path, cross))
			_, err := gate.Open(t.Context(), cross)
			require.ErrorIs(t, err, gate.ErrProjectScope)
		})
	}
}
