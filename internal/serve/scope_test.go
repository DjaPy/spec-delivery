package serve_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/serve"
	"github.com/djapy/spec-delivery/internal/serve/wire"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

type testRPC struct {
	stream net.Conn
	reader *wire.Reader
}

func startConnection(t *testing.T, root string) testRPC {
	t.Helper()
	client, server := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	srv := serve.New(root, server, server, discardLogger())
	go func() { done <- srv.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = client.Close()
		require.NoError(t, <-done)
	})
	return testRPC{stream: client, reader: wire.NewReader(client)}
}

func connect(t *testing.T, root string) testRPC {
	t.Helper()
	rpc := startConnection(t, root)
	init := rpc.call(t, "initialize", map[string]int{"protocol": wire.ProtocolVersion})
	require.Nil(t, init.Error)
	return rpc
}

func (c testRPC) call(t *testing.T, method string, params any) response {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	require.NoError(t, err)
	require.NoError(t, c.stream.SetDeadline(time.Now().Add(10*time.Second)))
	_, err = c.stream.Write(requestFrame(string(body)))
	require.NoError(t, err)
	for {
		frame, readErr := c.reader.Read()
		require.NoError(t, readErr)
		var got response
		require.NoError(t, json.Unmarshal(frame, &got))
		if len(got.ID) != 0 {
			return got
		}
	}
}

func (c testRPC) result(t *testing.T, method string, params, out any) {
	t.Helper()
	got := c.call(t, method, params)
	require.Nil(t, got.Error)
	require.NoError(t, json.Unmarshal(got.Result, out))
}

type contextResult struct {
	Root        string `json:"root"`
	GitRoot     string `json:"gitRoot"`
	ProjectPath string `json:"projectPath"`
	ScopeID     string `json:"scopeId"`
}

func (c testRPC) project(t *testing.T) contextResult {
	t.Helper()
	var got contextResult
	c.result(t, "project/context", struct{}{}, &got)
	require.NotEmpty(t, got.ScopeID)
	return got
}

func prepareScopedGate(t *testing.T, root string) gate.View {
	t.Helper()
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	started, err := ws.Start(t.Context(), "search", "1")
	require.NoError(t, err)
	vcstest.Write(t, started.Worktree, map[string]string{"shared.txt": "правка\n"})
	finished, err := ws.Finish(t.Context(), "search", "1")
	require.NoError(t, err)
	return finished
}

func TestScopeTokenRejectsForeignAndStaleConnection(t *testing.T) {
	t.Setenv("GIT_AUTHOR_DATE", "2000-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2000-01-01T00:00:00Z")
	tasks := "## 1. Шаг\n\n- [ ] 1.1 задача\n"
	repo := vcstest.Init(t, map[string]string{
		"projects/messages/openspec/changes/search/tasks.md": tasks,
		"projects/feed/openspec/changes/search/tasks.md":     tasks,
	})
	root := filepath.Join(repo, "projects", "messages")
	other := filepath.Join(repo, "projects", "feed")
	messages := prepareScopedGate(t, root)
	feed := prepareScopedGate(t, other)
	require.Equal(t, messages.Attempt.Number, feed.Attempt.Number)
	require.Equal(t, messages.Attempt.Post, feed.Attempt.Post)

	previous := connect(t, root).project(t)
	foreign := connect(t, other).project(t)
	client := connect(t, root)
	active := client.project(t)
	require.Equal(t, root, active.Root)
	require.Equal(t, repo, active.GitRoot)
	require.Equal(t, "projects/messages", active.ProjectPath)
	require.Equal(t, active, client.project(t))
	require.NotEqual(t, previous.ScopeID, active.ScopeID)
	require.NotEqual(t, foreign.ScopeID, active.ScopeID)

	for _, token := range []string{"", previous.ScopeID, foreign.ScopeID} {
		got := client.call(t, "gate/rollback", map[string]any{
			"change":  "search",
			"step":    "1",
			"attempt": messages.Attempt.Number,
			"post":    messages.Attempt.Post,
			"scopeId": token,
		})
		require.NotNil(t, got.Error)
		require.Equal(t, wire.CodeScopeConflict, got.Error.Code)
		require.Equal(t, map[string]any{"kind": "scope-conflict"}, got.Error.Data)
	}
	assertScopedGate(t, client, active.ScopeID, gate.StatePending)
	var rolled struct {
		ScopeID string `json:"scopeId"`
	}
	client.result(t, "gate/rollback", map[string]any{
		"change":  "search",
		"step":    "1",
		"attempt": messages.Attempt.Number,
		"post":    messages.Attempt.Post,
		"scopeId": active.ScopeID,
	}, &rolled)
	require.Equal(t, active.ScopeID, rolled.ScopeID)
	assertScopedGate(t, client, active.ScopeID, gate.StateRolledBack)
	otherClient := connect(t, other)
	otherContext := otherClient.project(t)
	assertScopedGate(t, otherClient, otherContext.ScopeID, gate.StatePending)
}

func assertScopedGate(t *testing.T, client testRPC, id string, state gate.State) {
	t.Helper()
	var got struct {
		ScopeID string `json:"scopeId"`
		Gates   []struct {
			State gate.State `json:"state"`
		} `json:"gates"`
	}
	client.result(t, "gate/show", map[string]string{"change": "search", "step": "1"}, &got)
	require.Equal(t, id, got.ScopeID)
	require.Len(t, got.Gates, 1)
	require.Equal(t, state, got.Gates[0].State)
}

func TestScopeStoreFailureKeepsReadyArtifactsReadable(t *testing.T) {
	root := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md":    "## 1. Шаг\n\n- [x] задача\n\n## Review\n\n- [x] ревью\n",
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
		"features/mail/context.md":          "# Почта\n",
		"features/mail/tasks.md":            "- [x] demo - Готовое изменение deps: none\n",
		"sdd.yaml":                          "checks:\n  full:\n    - {name: unit, run: 'true'}\n",
	})
	client := connect(t, root)
	client.project(t)
	ws, err := gate.Open(t.Context(), root)
	require.NoError(t, err)
	vcstest.Write(t, ws.Scope().StatePath(), map[string]string{"project-path": "подменённая область\n"})

	got := client.call(t, "status", struct{}{})
	require.Nil(t, got.Error)
	require.Contains(t, string(got.Result), `"demo"`)
	require.Contains(t, string(got.Result), `"tree-unknown"`)
	features := client.call(t, "feature/status", struct{}{})
	require.Nil(t, features.Error)
	require.Contains(t, string(features.Result), `"mail"`)
	require.Contains(t, string(features.Result), `"demo"`)
	unavailable := client.call(t, "gate/list", struct{}{})
	require.NotNil(t, unavailable.Error)
	require.Equal(t, wire.CodeScopeConflict, unavailable.Error.Code)
}

func twoArtifactProjects(t *testing.T) string {
	t.Helper()
	files := make(map[string]string)
	for _, name := range []string{"messages", "feed"} {
		files[name+"/openspec/changes/"+name+"-change/tasks.md"] = "## 1. Шаг\n\n- [x] задача\n\n## Review\n\n- [x] ревью\n"
		files[name+"/openspec/changes/"+name+"-change/proposal.md"] = "## Mode\n\ninteractive\n"
		files[name+"/features/"+name+"-feature/context.md"] = "Постановка " + name + "\n"
		files[name+"/features/"+name+"-feature/tasks.md"] = "- [x] " + name + "-change - Готовое изменение deps: none\n"
		files[name+"/sdd.yaml"] = "checks:\n  full:\n    - {name: unit, run: 'true'}\n"
	}
	return vcstest.Init(t, files)
}

func TestArtifactReadsDoNotFollowChangedProjectAlias(t *testing.T) {
	for _, when := range []string{"before-initialize", "after-baseline-before-context", "after-context"} {
		t.Run(when, func(t *testing.T) {
			repo := twoArtifactProjects(t)
			alias := filepath.Join(repo, "selected")
			require.NoError(t, os.Symlink("messages", alias))
			old := startConnection(t, alias)
			initialize := func() {
				var init struct{ Root string }
				old.result(t, "initialize", map[string]int{"protocol": wire.ProtocolVersion}, &init)
				require.Equal(t, alias, init.Root)
			}
			if when != "before-initialize" {
				initialize()
				waitStateChanged(t, old, true)
			}
			if when == "after-context" {
				bound := old.project(t)
				require.Equal(t, alias, bound.Root)
				require.Equal(t, "messages", bound.ProjectPath)
			}
			require.NoError(t, os.Remove(alias))
			require.NoError(t, os.Symlink("feed", alias))
			if when == "before-initialize" {
				initialize()
			} else {
				waitStateChanged(t, old, false)
			}
			if when == "after-baseline-before-context" {
				require.NoError(t, os.Remove(alias))
				require.NoError(t, os.Symlink("messages", alias))
			}
			conflict := old.call(t, "project/context", struct{}{})
			require.NotNil(t, conflict.Error)
			require.Equal(t, wire.CodeScopeConflict, conflict.Error.Code)
			assertArtifacts(t, old, alias, "messages", "feed", "tree-unknown")

			if when == "after-baseline-before-context" {
				require.NoError(t, os.Remove(alias))
				require.NoError(t, os.Symlink("feed", alias))
			}
			fresh := connect(t, alias)
			require.Equal(t, "feed", fresh.project(t).ProjectPath)
			assertArtifacts(t, fresh, alias, "feed", "messages", "checks-stale")
		})
	}
}

func assertArtifacts(t *testing.T, rpc testRPC, root, want, other, statusReason string) {
	t.Helper()
	for _, tc := range []struct {
		method, artifact, content string
	}{
		{"status", "-change", statusReason},
		{"feature/status", "-feature", "Постановка " + want},
	} {
		got := rpc.call(t, tc.method, struct{}{})
		require.Nil(t, got.Error)
		var decoded struct{ Root string }
		require.NoError(t, json.Unmarshal(got.Result, &decoded))
		require.Equal(t, root, decoded.Root)
		require.Contains(t, string(got.Result), want+tc.artifact)
		require.Contains(t, string(got.Result), tc.content)
		require.NotContains(t, string(got.Result), other+tc.artifact)
	}
}

func TestArtifactReadsRejectInPlaceReplacement(t *testing.T) {
	for _, dir := range []string{".", "openspec"} {
		t.Run(dir, func(t *testing.T) {
			repo := twoArtifactProjects(t)
			root := filepath.Join(repo, "messages")
			client := connect(t, root)
			client.project(t)
			selected := filepath.Join(root, dir)
			require.NoError(t, os.Rename(selected, filepath.Join(repo, "original")))
			require.NoError(t, os.Rename(filepath.Join(repo, "feed", dir), selected))
			for _, method := range []string{"status", "feature/status"} {
				got := client.call(t, method, struct{}{})
				require.NotNil(t, got.Error)
				require.Equal(t, wire.CodeOperationFailed, got.Error.Code)
				require.Contains(t, got.Error.Message, "заменён либо недоступен")
				require.Empty(t, got.Result)
				require.NotContains(t, got.Error.Data, "partial")
			}
			got := client.call(t, "project/context", struct{}{})
			require.NotNil(t, got.Error)
			require.Equal(t, wire.CodeScopeConflict, got.Error.Code)
		})
	}
}

func TestCrossCheckoutAliasDoesNotBind(t *testing.T) {
	repo := twoArtifactProjects(t)
	foreign := newRepo(t)
	alias := filepath.Join(repo, "cross-checkout")
	require.NoError(t, os.Symlink(foreign, alias))
	got := connect(t, alias).call(t, "project/context", struct{}{})
	require.NotNil(t, got.Error)
	require.Equal(t, wire.CodeScopeUnavailable, got.Error.Code)
}

func TestRPCRejectsGitReplacedAfterObservationBaseline(t *testing.T) {
	repo := twoArtifactProjects(t)
	root := filepath.Join(repo, "messages")
	replacement := newRepo(t)
	client := connect(t, root)
	waitStateChanged(t, client, true)

	gitDir := filepath.Join(repo, ".git")
	require.NoError(t, os.Rename(gitDir, filepath.Join(repo, "original-git")))
	require.NoError(t, os.Rename(filepath.Join(replacement, ".git"), gitDir))

	got := client.call(t, "project/context", struct{}{})
	require.NotNil(t, got.Error)
	require.Equal(t, wire.CodeScopeConflict, got.Error.Code)
	assertArtifacts(t, client, root, "messages", "feed", "tree-unknown")
	require.Equal(t, "messages", connect(t, root).project(t).ProjectPath)
}

func TestObserverNotifiesScopeLossBeforeNextRPC(t *testing.T) {
	root := newRepo(t)
	client := connect(t, root)
	waitStateChanged(t, client, true)
	client.project(t)
	gitDir := filepath.Join(root, ".git")
	hidden := filepath.Join(root, "git-metadata")
	require.NoError(t, os.Rename(gitDir, hidden))
	waitStateChanged(t, client, false)
	require.NoError(t, os.Rename(hidden, gitDir))
	got := client.call(t, "project/context", struct{}{})
	require.NotNil(t, got.Error)
	require.Equal(t, wire.CodeScopeConflict, got.Error.Code)
}

func waitStateChanged(t *testing.T, client testRPC, initial bool) {
	t.Helper()
	require.NoError(t, client.stream.SetReadDeadline(time.Now().Add(5*time.Second)))
	for {
		frame, err := client.reader.Read()
		require.NoError(t, err)
		var got struct {
			Method string `json:"method"`
			Params struct {
				Initial bool `json:"initial"`
			} `json:"params"`
		}
		require.NoError(t, json.Unmarshal(frame, &got))
		if got.Method == "state/changed" && got.Params.Initial == initial {
			return
		}
	}
}

func TestScopeUnavailableAndLossDoNotHideArtifacts(t *testing.T) {
	root := newRepo(t)
	client := connect(t, root)
	client.project(t)
	gitDir := filepath.Join(root, ".git")
	hidden := filepath.Join(root, "git-metadata")
	require.NoError(t, os.Rename(gitDir, hidden))
	fresh := connect(t, root)
	for _, tc := range []struct {
		client testRPC
		code   int
	}{
		{fresh, wire.CodeScopeUnavailable},
		{client, wire.CodeScopeConflict},
	} {
		for _, method := range []string{"project/context", "gate/list", "run/list"} {
			got := tc.client.call(t, method, struct{}{})
			require.NotNil(t, got.Error)
			require.Equal(t, tc.code, got.Error.Code)
		}
		for _, method := range []string{"status", "feature/status"} {
			got := tc.client.call(t, method, struct{}{})
			require.Nil(t, got.Error)
			if method == "status" {
				require.Contains(t, string(got.Result), `"demo"`)
			}
		}
	}
	require.NoError(t, os.Rename(hidden, gitDir))
	fresh.project(t)
	got := client.call(t, "project/context", struct{}{})
	require.NotNil(t, got.Error)
	require.Equal(t, wire.CodeScopeConflict, got.Error.Code)
}
