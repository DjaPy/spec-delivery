package observe

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestDiff(t *testing.T) {
	pending := gate.Gate{Change: "demo", Step: "1", Attempts: []gate.Attempt{
		{Number: 1, Post: "post", State: gate.StatePending},
	}}
	accepted := pending
	accepted.Attempts = []gate.Attempt{{Number: 1, Post: "post", State: gate.StateAccepted}}
	progress := gate.RunHeader{ID: "run1", Kind: "step", Phase: "agent", State: "running"}
	changed := Event{Method: "state/changed", Params: StateChanged{}}
	gateEvent := Event{Method: "gate/pending", Params: GatePending{Change: "demo", Step: "1", Attempt: 1, Post: "post"}}
	runEvent := Event{Method: "run/progress", Params: RunProgress(progress)}
	tests := []struct {
		name       string
		prev, next snapshot
		want       []Event
	}{
		{name: "покой"},
		{
			name: "возвращение в pending с прежним post",
			prev: snapshot{gates: map[string]gate.Gate{"demo/1": accepted}},
			next: snapshot{gates: map[string]gate.Gate{"demo/1": pending}},
			want: []Event{changed, gateEvent},
		},
		{
			name: "закрытие гейта",
			prev: snapshot{gates: map[string]gate.Gate{"demo/1": pending}},
			next: snapshot{gates: map[string]gate.Gate{"demo/1": accepted}},
			want: []Event{changed},
		},
		{
			name: "удаление гейта",
			prev: snapshot{gates: map[string]gate.Gate{"demo/1": pending}},
			want: []Event{changed},
		},
		{
			name: "начало прогона",
			prev: snapshot{runs: map[string]gate.RunHeader{}},
			next: snapshot{runs: map[string]gate.RunHeader{"run1": progress}},
			want: []Event{changed, runEvent},
		},
		{
			name: "первое успешное чтение прежних записей после ошибки",
			next: snapshot{
				gates: map[string]gate.Gate{"demo/1": pending},
				runs:  map[string]gate.RunHeader{"run1": progress},
			},
			want: []Event{changed},
		},
		{
			name: "первое успешное чтение пустого списка прогонов",
			next: snapshot{runs: map[string]gate.RunHeader{}},
			want: []Event{changed},
		},
		{
			name: "удаление прогона",
			prev: snapshot{runs: map[string]gate.RunHeader{"run1": progress}},
			want: []Event{changed},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, diff(tc.prev, tc.next)) })
	}
}

func TestOpenSpecWithoutGit(t *testing.T) {
	for _, test := range []struct {
		name  string
		noGit bool
	}{
		{name: "нет репозитория"},
		{name: "нет git в PATH", noGit: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.noGit {
				t.Setenv("PATH", t.TempDir())
			}
			root := t.TempDir()
			name := "openspec/changes/demo/tasks.md"
			vcstest.Write(t, root, map[string]string{name: "- [ ] задача\n"})
			obs := baseline(t, root)
			rewrite(t, root, name, "- [x] задача\n")
			requireChanged(t, poll(t, obs))
			vcstest.Write(t, root, map[string]string{"openspec/specs/demo/spec.md": "спецификация\n"})
			requireChanged(t, poll(t, obs))
			require.NoError(t, os.Remove(filepath.Join(root, name)))
			requireChanged(t, poll(t, obs))
			require.Empty(t, poll(t, obs))
		})
	}
}

func TestObserverDoesNotFollowArtifactLinks(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	vcstest.Write(t, other, map[string]string{"spec.md": "первая\n"})
	require.NoError(t, os.Symlink(other, filepath.Join(root, "features")))
	obs := baseline(t, root)
	rewrite(t, other, "spec.md", "вторая\n")
	require.Empty(t, poll(t, obs))
}

func TestObserverReadsGitWithoutWrites(t *testing.T) {
	root := vcstest.Init(t, map[string]string{"src.txt": "clean\n", ".gitignore": "ignored*\n"})
	obs := baseline(t, root)
	vcstest.Write(t, root, map[string]string{"src.txt": "first\n", "ignored.txt": "вне состояния\n"})
	requireChanged(t, poll(t, obs))
	rewrite(t, root, "src.txt", "other\n")
	requireChanged(t, poll(t, obs))
	rewrite(t, root, "ignored.txt", "снова вне состояния\n")
	require.Empty(t, poll(t, obs))

	vcstest.Git(t, root, "add", "src.txt")
	indexPath := filepath.Join(root, ".git", "index")
	before, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	info, err := os.Stat(indexPath)
	require.NoError(t, err)
	requireChanged(t, poll(t, obs))
	vcstest.Git(t, root, "branch", "next")
	requireChanged(t, poll(t, obs))
	vcstest.Git(t, root, "symbolic-ref", "HEAD", "refs/heads/next")
	requireChanged(t, poll(t, obs))
	vcstest.Write(t, root, map[string]string{"new.txt": "first\n"})
	requireChanged(t, poll(t, obs))
	rewrite(t, root, "new.txt", "other\n")
	requireChanged(t, poll(t, obs))
	require.NoError(t, os.Remove(filepath.Join(root, "new.txt")))
	requireChanged(t, poll(t, obs))
	require.Empty(t, poll(t, obs))

	after, err := os.ReadFile(indexPath)
	require.NoError(t, err)
	readInfo, err := os.Stat(indexPath)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Equal(t, info.ModTime(), readInfo.ModTime())
	require.NoDirExists(t, filepath.Join(root, gate.StateDir))
}

func TestObserverTracksGitWithSymbolicRemoteHead(t *testing.T) {
	root := vcstest.Init(t, map[string]string{"openspec/.keep": "", "src.txt": "исходник\n"})
	vcstest.Git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	vcstest.Git(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	obs := baseline(t, root)
	vcstest.Write(t, root, map[string]string{"src.txt": "правка\n"})
	requireChanged(t, poll(t, obs))
}

func TestObserverPublishesSavedGateOnly(t *testing.T) {
	f := startGate(t)
	root, wt, ws := f.root, f.worktree, f.ws
	obs := baseline(t, root)
	vcstest.Write(t, wt, map[string]string{"src.txt": "first\n"})
	first, err := ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	requirePending(t, poll(t, obs), first.Attempt.Post)

	rewrite(t, wt, "src.txt", "other\n")
	requireChanged(t, poll(t, obs))
	// Update the ref on its own, as if finish had been interrupted before writing the YAML.
	ref := "refs/sdd-v2/projects/" + ws.Scope().Key + "/demo/1/1/post"
	vcstest.Git(t, root, "update-ref", ref, first.Attempt.Pre, first.Attempt.Post)
	require.Empty(t, poll(t, obs))
	second, err := ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.NotEqual(t, first.Attempt.Post, second.Attempt.Post)
	requirePending(t, poll(t, obs), second.Attempt.Post)
	require.Empty(t, poll(t, obs))

	_, err = ws.DecideWithReason(t.Context(), "demo", "1", gate.StateAccepted, "", "проверка наблюдения")
	require.NoError(t, err)
	requireChanged(t, poll(t, obs))
	rewrite(t, wt, "src.txt", "third\n")
	requireChanged(t, poll(t, obs))
	require.NoError(t, os.Remove(filepath.Join(ws.Scope().StatePath(), "gates", "demo", "1", "gate.yaml")))
	requireChanged(t, poll(t, obs))
	rewrite(t, wt, "src.txt", "forth\n")
	requireChanged(t, poll(t, obs))
	require.Empty(t, poll(t, obs))
}

func TestObserverKeepsStateInsideSelectedProject(t *testing.T) {
	tasks := "## 1. Шаг\n\n- [ ] 1.1 задача\n"
	main := vcstest.Init(t, map[string]string{
		"messages/openspec/changes/demo/tasks.md": tasks,
		"feed/openspec/changes/demo/tasks.md":     tasks,
	})
	root := filepath.Join(main, "messages")
	own := startInProject(t, root)
	peer := startInProject(t, filepath.Join(main, "feed"))
	obs := baseline(t, root)
	peerRun := gate.NewRunRecord("demo", "1", "test", "")
	require.NoError(t, peer.ws.SaveExecution(peerRun))
	vcstest.Write(t, peer.worktree, map[string]string{"shared.txt": "сосед\n"})
	_, err := peer.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	for _, event := range poll(t, obs) {
		require.Equal(t, "state/changed", event.Method)
	}
	ownRun := gate.NewRunRecord("demo", "1", "test", "")
	ownRun.Phase = gate.PhaseAgent
	require.NoError(t, own.ws.SaveExecution(ownRun))
	vcstest.Write(t, own.worktree, map[string]string{"shared.txt": "свой\n"})
	finished, err := own.ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.Equal(t, []Event{
		{Method: "state/changed", Params: StateChanged{}},
		{
			Method: "gate/pending",
			Params: GatePending{Change: "demo", Step: "1", Attempt: 1, Post: finished.Attempt.Post},
		},
		{Method: "run/progress", Params: RunProgress{ID: ownRun.ID, Kind: "step", Phase: "agent", State: "running"}},
	}, poll(t, obs))
}

func TestObserverTracksCommentsAndChecks(t *testing.T) {
	f := startGate(t)
	root, wt, ws := f.root, f.worktree, f.ws
	vcstest.Write(t, wt, map[string]string{"src.txt": "first\n"})
	_, err := ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	obs := baseline(t, root)
	_, err = ws.Comment(t.Context(), "demo", "1", "src.txt", 1, "замечание")
	require.NoError(t, err)
	requireChanged(t, poll(t, obs))
	checksTree := vcstest.Git(t, wt, "rev-parse", "HEAD^{tree}")
	now := time.Now().UTC()
	run := checks.Run{
		Level: checks.LevelFast, Tree: checksTree, TreeAfter: checksTree, State: checks.StatePassed,
		Started: now, Finished: now,
		Checks: []checks.Result{{Name: "unit", Run: "true", State: checks.StatePassed, Exited: true}},
	}
	require.NoError(t, ws.SaveRun(run))
	requireChanged(t, poll(t, obs))
	run.Checks[0].Run = "true # повторный прогон"
	require.NoError(t, ws.SaveRun(run))
	requireChanged(t, poll(t, obs))
	for _, path := range []string{"gates/demo/1/comments.yaml", "runs/checks/" + checksTree + "/fast.yaml"} {
		require.NoError(t, os.Remove(filepath.Join(ws.Scope().StatePath(), path)))
		requireChanged(t, poll(t, obs))
	}
	require.Empty(t, poll(t, obs))
}

func TestObserverRetainsFailedSource(t *testing.T) {
	f := startGate(t)
	root, wt, ws := f.root, f.worktree, f.ws
	vcstest.Write(t, wt, map[string]string{"src.txt": "first\n"})
	_, err := ws.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	obs := baseline(t, root)
	state := ws.Scope().StatePath()
	gateFile := "gates/demo/1/gate.yaml"
	saved, err := os.ReadFile(filepath.Join(state, gateFile))
	require.NoError(t, err)
	vcstest.Write(t, state, map[string]string{gateFile: "attempts: [недописано\n"})
	run := gate.NewRunRecord("demo", "1", "test", "")
	require.NoError(t, ws.SaveExecution(run))
	events, err := obs.Poll(t.Context())
	require.ErrorContains(t, err, "прочитать сохранённые гейты")
	require.Equal(t, []Event{
		{Method: "state/changed", Params: StateChanged{}},
		{Method: "run/progress", Params: RunProgress{ID: run.ID, Kind: "step", Phase: "start", State: "running"}},
	}, events)
	events, err = obs.Poll(t.Context())
	require.Error(t, err)
	require.Empty(t, events)

	vcstest.Write(t, state, map[string]string{gateFile: string(saved)})
	require.Empty(t, poll(t, obs))
	run.Phase = gate.PhaseAgent
	require.NoError(t, ws.SaveExecution(run))
	require.Equal(t, []Event{
		{Method: "state/changed", Params: StateChanged{}},
		{Method: "run/progress", Params: RunProgress{ID: run.ID, Kind: "step", Phase: "agent", State: "running"}},
	}, poll(t, obs))
	run.Tail = "вывод"
	require.NoError(t, ws.SaveExecution(run))
	requireChanged(t, poll(t, obs))
	require.NoError(t, os.Remove(filepath.Join(state, "runs", run.ID+".yaml")))
	requireChanged(t, poll(t, obs))
	require.Empty(t, poll(t, obs))
}

type gateFixture struct {
	root     string
	worktree string
	ws       gate.Workspace
}

func startGate(t *testing.T) gateFixture {
	t.Helper()
	root := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
		"src.txt":                        "clean\n",
	})
	return startInProject(t, root)
}

func startInProject(t *testing.T, root string) gateFixture {
	t.Helper()
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	view, err := ws.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	return gateFixture{root: root, worktree: view.Worktree, ws: ws}
}

func baseline(t *testing.T, root string) *Observer {
	t.Helper()
	obs := New(root)
	require.NoError(t, obs.Baseline(t.Context()))
	require.Empty(t, poll(t, obs))
	return obs
}

func poll(t *testing.T, obs *Observer) []Event {
	t.Helper()
	events, err := obs.Poll(t.Context())
	require.NoError(t, err)
	return events
}

// rewrite restores the mtime so the test catches code that checks metadata
// instead of reading the file contents.
func rewrite(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	info, err := os.Stat(path)
	require.NoError(t, err)
	vcstest.Write(t, root, map[string]string{name: content})
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
}

func requireChanged(t *testing.T, events []Event) {
	t.Helper()
	require.Equal(t, []Event{{Method: "state/changed", Params: StateChanged{}}}, events)
}

func requirePending(t *testing.T, events []Event, post string) {
	t.Helper()
	require.Equal(t, []Event{
		{Method: "state/changed", Params: StateChanged{}},
		{Method: "gate/pending", Params: GatePending{Change: "demo", Step: "1", Attempt: 1, Post: post}},
	}, events)
}
