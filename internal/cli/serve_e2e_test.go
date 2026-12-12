package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/chains"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/observe"
	"github.com/djapy/spec-delivery/internal/serve/wire"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

// liveSDD represents a real CLI subprocess. A separate stdout pipe lets tests
// wait for the process and check for EOF independently. Deadlines prevent hangs if the protocol breaks.
type liveSDD struct {
	cmd    *osexec.Cmd
	stdin  io.WriteCloser
	stdout *os.File
	stderr *bytes.Buffer
	ctx    context.Context
	waited bool
}

type subprocessSDD struct {
	bin, cwd, root string
}

func newSubprocessSDD(t *testing.T, root string) subprocessSDD {
	t.Helper()
	bin, err := filepath.Abs("../../bin/sdd")
	require.NoError(t, err)
	require.FileExists(t, bin, "соберите CLI через make test")
	return subprocessSDD{bin: bin, cwd: t.TempDir(), root: root}
}

func (s subprocessSDD) command(ctx context.Context, args ...string) *osexec.Cmd {
	args = append(args, "--root", s.root)
	cmd := osexec.CommandContext(ctx, s.bin, args...)
	cmd.Dir = s.cwd
	cmd.WaitDelay = time.Second
	return cmd
}

func (s subprocessSDD) run(t *testing.T, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := s.command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "%v: %s", args, stderr.String())
	return out
}

func (s subprocessSDD) start(t *testing.T, env []string, args ...string) *liveSDD {
	t.Helper()
	return s.startWithDiagnostics(t, env, nil, args...)
}

// A separate diagnostics sink lets the backpressure test keep stderr full.
func (s subprocessSDD) startWithDiagnostics(
	t *testing.T, env []string, diagnostics io.Writer, args ...string,
) *liveSDD {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	cmd := s.command(ctx, args...)
	cmd.Env = append(cmd.Environ(), env...)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stdin.Close() })
	stdout, childOut, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = stdout.Close() })
	defer childOut.Close()
	proc := &liveSDD{cmd: cmd, stdin: stdin, stdout: stdout, stderr: &bytes.Buffer{}, ctx: ctx}
	if diagnostics == nil {
		diagnostics = proc.stderr
	}
	cmd.Stdout, cmd.Stderr = childOut, diagnostics
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if !proc.waited {
			cancel()
			_ = cmd.Wait()
		}
		if t.Failed() && proc.stderr.Len() > 0 {
			t.Logf("%v, stderr: %s", args, proc.stderr.String())
		}
	})
	return proc
}

func (p *liveSDD) wait(t *testing.T, code int) {
	t.Helper()
	// Wait alone can't impose a deadline starting when the client requests
	// shutdown of an already running connection.
	done := make(chan error, 1)
	p.waited = true
	go func() { done <- p.cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(12 * time.Second):
		_ = p.cmd.Process.Kill()
		<-done
		t.Fatal("sdd не завершился после остановки соединения")
	}
	require.NoError(t, p.ctx.Err())
	require.Equal(t, code, p.cmd.ProcessState.ExitCode(), "ошибка: %v, stderr: %s", err, p.stderr.String())
	if code == CodeOK {
		require.NoError(t, err)
	}
}

func (p *liveSDD) commandOutput(t *testing.T, code int) []byte {
	t.Helper()
	deadline, ok := p.ctx.Deadline()
	require.True(t, ok)
	require.NoError(t, p.stdout.SetReadDeadline(deadline))
	out, err := io.ReadAll(p.stdout)
	require.NoError(t, err)
	p.wait(t, code)
	return out
}

func (p *liveSDD) readDeadline(t *testing.T) {
	t.Helper()
	require.NoError(t, p.stdout.SetReadDeadline(time.Now().Add(10*time.Second)))
}

type subprocessRPC struct {
	*liveSDD
	frames  *wire.Reader
	events  []rpcMessage
	scopeID string
}

type subprocessProjectContext struct {
	Root        string `json:"root"`
	GitRoot     string `json:"gitRoot"`
	ProjectPath string `json:"projectPath"`
	ScopeID     string `json:"scopeId"`
}

type rpcMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Error   *struct {
		Code int `json:"code"`
		Data struct {
			Kind    string          `json:"kind"`
			SDDCode int             `json:"sddCode"`
			Partial json.RawMessage `json:"partial"`
		} `json:"data"`
	} `json:"error"`
}

func (s subprocessSDD) connect(t *testing.T, env []string) *subprocessRPC {
	t.Helper()
	proc := s.start(t, env, "serve", "--stdio")
	client := &subprocessRPC{liveSDD: proc, frames: wire.NewReader(proc.stdout)}
	var hello struct {
		Protocol int      `json:"protocol"`
		Root     string   `json:"root"`
		Methods  []string `json:"methods"`
	}
	result := client.call(t, "initialize", map[string]int{"protocol": 2})
	require.NoError(t, json.Unmarshal(result, &hello))
	require.Equal(t, 2, hello.Protocol)
	require.Equal(t, s.root, hello.Root)
	require.Contains(t, hello.Methods, "project/context")
	require.Contains(t, hello.Methods, "step/run")
	return client
}

func (c *subprocessRPC) bindScope(t *testing.T) subprocessProjectContext {
	t.Helper()
	var project subprocessProjectContext
	body := c.call(t, "project/context", struct{}{})
	require.NoError(t, json.Unmarshal(body, &project))
	require.NotEmpty(t, project.ScopeID)
	c.scopeID = project.ScopeID
	return project
}

func (c *subprocessRPC) send(t *testing.T, id, method string, params any) {
	t.Helper()
	req := struct {
		Version string `json:"jsonrpc"`
		ID      string `json:"id,omitempty"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{Version: "2.0", ID: id, Method: method, Params: params}
	body, err := json.Marshal(req)
	require.NoError(t, err)
	_, err = c.stdin.Write(frame(string(body)))
	require.NoError(t, err)
}

func (c *subprocessRPC) read(t *testing.T) rpcMessage {
	t.Helper()
	c.readDeadline(t)
	body, err := c.frames.Read()
	require.NoError(t, err)
	var msg rpcMessage
	require.NoError(t, json.Unmarshal(body, &msg))
	require.Equal(t, "2.0", msg.Version)
	return msg
}

func (c *subprocessRPC) response(t *testing.T, id string) rpcMessage {
	t.Helper()
	for {
		msg := c.read(t)
		if len(msg.ID) != 0 {
			require.JSONEq(t, strconv.Quote(id), string(msg.ID))
			return msg
		}
		require.NotEmpty(t, msg.Method)
		c.events = append(c.events, msg)
	}
}

func (c *subprocessRPC) call(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	c.send(t, method, method, params)
	return c.response(t, method).success(t)
}

// scopedPayload checks the RPC envelope and leaves the document comparable to CLI JSON.
func (c *subprocessRPC) scopedPayload(t *testing.T, body json.RawMessage) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &fields))
	require.NotEmpty(t, c.scopeID)
	require.JSONEq(t, strconv.Quote(c.scopeID), string(fields["scopeId"]))
	delete(fields, "scopeId")
	payload, err := json.Marshal(fields)
	require.NoError(t, err)
	return payload
}

func (c *subprocessRPC) callScoped(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	return c.scopedPayload(t, c.call(t, method, params))
}

func (c *subprocessRPC) event(t *testing.T, matches func(rpcMessage) bool) {
	t.Helper()
	for _, msg := range c.events {
		if matches(msg) {
			return
		}
	}
	for {
		msg := c.read(t)
		require.Empty(t, msg.ID, "ожидалось уведомление, не ответ")
		require.NotEmpty(t, msg.Method)
		c.events = append(c.events, msg)
		if matches(msg) {
			return
		}
	}
}

func (c *subprocessRPC) close(t *testing.T) {
	t.Helper()
	require.NoError(t, c.stdin.Close())
	c.wait(t, CodeOK)
	// The observer may have emitted more events, but stdout contains nothing else.
	c.readDeadline(t)
	for {
		body, err := c.frames.Read()
		if err == io.EOF {
			return
		}
		require.NoError(t, err)
		var msg rpcMessage
		require.NoError(t, json.Unmarshal(body, &msg))
		require.Equal(t, "2.0", msg.Version)
		require.Empty(t, msg.ID)
		require.NotEmpty(t, msg.Method)
		c.events = append(c.events, msg)
	}
}

func (m rpcMessage) success(t *testing.T) json.RawMessage {
	t.Helper()
	require.Nil(t, m.Error, "ответ: %+v", m.Error)
	require.NotEmpty(t, m.Result)
	return m.Result
}

func (m rpcMessage) failure(t *testing.T, code int, kind string) {
	t.Helper()
	require.NotNil(t, m.Error)
	require.Equal(t, code, m.Error.Code)
	require.Equal(t, kind, m.Error.Data.Kind)
	require.Empty(t, m.Result)
}

// heldPi controls a pi stub that waits for an explicit release instead of a timer.
// The client always sees an unfinished run, and shutdown tests can check the agent's PID.
type heldPi struct {
	pidFile, releaseFile string
}

func installHeldPi(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
printf 'результат исполнителя\n' > a.txt
printf 'служебный вывод исполнителя\n'
printf '%s\n' "$$" > "$SDD_TEST_PI_PID"
while [ -d "${SDD_TEST_PI_RELEASE%/*}" ] && [ ! -f "$SDD_TEST_PI_RELEASE" ]; do sleep 0.05; done
if [ "$SDD_TEST_PI_FAIL" = yes ]; then exit 7; fi
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pi"), []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func newHeldPi(t *testing.T) heldPi {
	t.Helper()
	dir := t.TempDir()
	a := heldPi{pidFile: filepath.Join(dir, "pid"), releaseFile: filepath.Join(dir, "release")}
	t.Cleanup(func() { a.release(t) })
	return a
}

func (a heldPi) env() []string {
	return []string{"SDD_TEST_PI_PID=" + a.pidFile, "SDD_TEST_PI_RELEASE=" + a.releaseFile}
}

func (a heldPi) release(t *testing.T) {
	t.Helper()
	require.NoError(t, os.WriteFile(a.releaseFile, nil, 0o600))
}

func (a heldPi) pid(t *testing.T) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(a.pidFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil && pid > 0
	}, 8*time.Second, 20*time.Millisecond, "проверочный исполнитель не запустился")
	return pid
}

type subprocessRun struct {
	ID      string        `json:"id"`
	Phase   gate.Phase    `json:"phase"`
	State   gate.RunState `json:"state"`
	Pending bool          `json:"gatePending"`
	Post    string        `json:"post"`
}

type subprocessRunDoc struct {
	Run subprocessRun `json:"run"`
}

type subprocessRunResult struct {
	Run     subprocessRunDoc `json:"run"`
	SDDCode int              `json:"sddCode"`
}

type subprocessGate struct {
	Change   string         `json:"change"`
	Step     string         `json:"step"`
	Attempt  int            `json:"attempt"`
	Post     string         `json:"post"`
	State    gate.State     `json:"state"`
	Refine   gate.Refine    `json:"refine"`
	Comments []gate.Comment `json:"comments"`
	Files    []struct {
		Path string `json:"path"`
	} `json:"files"`
}

func readGate(t *testing.T, body []byte) subprocessGate {
	t.Helper()
	var doc struct {
		Gates []subprocessGate `json:"gates"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	require.Len(t, doc.Gates, 1)
	return doc.Gates[0]
}

func waitForActiveRun(t *testing.T, c *subprocessRPC, otherID string) subprocessRun {
	t.Helper()
	var id string
	c.event(t, func(msg rpcMessage) bool {
		if msg.Method != "run/progress" {
			return false
		}
		var progress observe.RunProgress
		require.NoError(t, json.Unmarshal(c.scopedPayload(t, msg.Params), &progress))
		if progress.ID == otherID || progress.Phase != string(gate.PhaseAgent) {
			return false
		}
		require.Equal(t, "step", progress.Kind)
		require.Equal(t, string(gate.RunRunning), progress.State)
		id = progress.ID
		return true
	})
	require.NotEmpty(t, id)
	var doc subprocessRunDoc
	result := c.callScoped(t, "run/show", map[string]string{"id": id})
	require.NoError(t, json.Unmarshal(result, &doc))
	require.Equal(t, id, doc.Run.ID)
	require.Equal(t, gate.PhaseAgent, doc.Run.Phase)
	require.Equal(t, gate.RunRunning, doc.Run.State)
	return doc.Run
}

func waitForPendingGate(t *testing.T, c *subprocessRPC, g subprocessGate) {
	t.Helper()
	c.event(t, func(msg rpcMessage) bool {
		if msg.Method != "gate/pending" {
			return false
		}
		var event observe.GatePending
		require.NoError(t, json.Unmarshal(c.scopedPayload(t, msg.Params), &event))
		return event == (observe.GatePending{Change: g.Change, Step: g.Step, Attempt: g.Attempt, Post: g.Post})
	})
}

func initialObservation(msg rpcMessage) bool {
	if msg.Method != "state/changed" {
		return false
	}
	var change observe.StateChanged
	err := json.Unmarshal(msg.Params, &change)
	return err == nil && change.Initial
}

func TestServeSubprocessRunAndReconnect(t *testing.T) {
	root := runnableProject(t)
	installHeldPi(t)
	agent := newHeldPi(t)
	sdd := newSubprocessSDD(t, root)
	client := sdd.connect(t, agent.env())
	status := client.call(t, "status", nil)
	require.JSONEq(t, string(sdd.run(t, "status", "--json")), string(status))
	project := client.bindScope(t)
	require.Equal(t, root, project.Root)
	require.Equal(t, root, project.GitRoot)
	require.Equal(t, ".", project.ProjectPath)
	client.event(t, initialObservation)

	runParams := map[string]string{"change": "demo", "step": "1", "agent": "pi", "scopeId": client.scopeID}
	applyParams := map[string]string{"change": "demo", "agent": "pi", "scopeId": client.scopeID}
	client.send(t, "", "step/run", runParams)
	client.send(t, "", "apply", applyParams)
	require.JSONEq(t, `{"schema":1,"runs":[]}`, string(client.callScoped(t, "run/list", nil)))
	require.NoDirExists(t, fixtureChangeWorktree(root, "demo"))

	client.send(t, "running", "step/run", runParams)
	agent.pid(t)
	active := waitForActiveRun(t, client, "")
	client.send(t, "extra", "apply", applyParams)
	client.response(t, "extra").failure(t, wire.CodeBusy, "busy")
	agent.release(t)
	var finished subprocessRunResult
	result := client.scopedPayload(t, client.response(t, "running").success(t))
	require.NoError(t, json.Unmarshal(result, &finished))
	require.Equal(t, CodeGatePending, finished.SDDCode)
	require.Equal(t, active.ID, finished.Run.Run.ID)
	require.Equal(t, gate.RunPending, finished.Run.Run.State)
	require.True(t, finished.Run.Run.Pending)
	require.NotEmpty(t, finished.Run.Run.Post)
	first := readGate(t, client.callScoped(t, "gate/list", nil))
	require.Equal(t, finished.Run.Run.Post, first.Post)
	waitForPendingGate(t, client, first)
	client.close(t)

	client = sdd.connect(t, nil)
	reconnected := client.bindScope(t)
	require.NotEqual(t, project.ScopeID, reconnected.ScopeID)
	old := readGate(t, client.callScoped(t, "gate/list", nil))
	require.Equal(t, first, old)
	require.Equal(t, gate.StatePending, old.State)
	client.event(t, initialObservation)
	checkGateSubprocessDecisions(t, sdd, client, old)
	client.close(t)
}

func checkGateSubprocessDecisions(t *testing.T, sdd subprocessSDD, c *subprocessRPC, old subprocessGate) {
	t.Helper()
	address := map[string]string{"change": old.Change, "step": old.Step}
	oldDoc := c.callScoped(t, "gate/show", address)
	oldVersion := map[string]any{
		"change": old.Change, "step": old.Step, "attempt": old.Attempt, "post": old.Post, "scopeId": c.scopeID,
	}
	c.send(t, "", "gate/comment", map[string]any{
		"change": old.Change, "step": old.Step, "attempt": old.Attempt, "post": old.Post, "scopeId": c.scopeID,
		"file": "a.txt", "line": 1, "text": "не должно быть комментария",
	})
	c.send(t, "", "gate/accept", oldVersion)
	c.send(t, "", "gate/rollback", oldVersion)
	c.send(t, "", "gate/refine", map[string]any{
		"change": old.Change, "step": old.Step, "attempt": old.Attempt, "post": old.Post, "scopeId": c.scopeID,
		"kind": "code",
	})
	require.JSONEq(t, string(oldDoc), string(c.callScoped(t, "gate/show", address)))
	worktree := fixtureChangeWorktree(sdd.root, old.Change)
	report := filepath.Join(worktree, "openspec", "changes", old.Change, "report.md")
	require.NoFileExists(t, report)
	text, err := os.ReadFile(filepath.Join(worktree, "a.txt"))
	require.NoError(t, err)
	require.Equal(t, "результат исполнителя\n", string(text))

	const updated = "результат из второго терминала\n"
	vcstest.Write(t, worktree, map[string]string{"a.txt": updated})
	sdd.run(t, "step", "finish", old.Change, old.Step)
	newDoc := c.callScoped(t, "gate/show", address)
	fresh := readGate(t, newDoc)
	require.Equal(t, old.Attempt, fresh.Attempt)
	require.NotEmpty(t, fresh.Post)
	require.NotEqual(t, old.Post, fresh.Post)
	require.Equal(t, gate.StatePending, fresh.State)
	waitForPendingGate(t, c, fresh)

	oldVersion["reason"] = "устаревшее решение не должно применяться"
	c.send(t, "stale", "gate/accept", oldVersion)
	c.response(t, "stale").failure(t, -32001, "gate-conflict")
	require.NoFileExists(t, report)
	require.JSONEq(t, string(newDoc), string(c.callScoped(t, "gate/show", address)))
	text, err = os.ReadFile(filepath.Join(worktree, "a.txt"))
	require.NoError(t, err)
	require.Equal(t, updated, string(text))

	const reason = "принята актуальная версия"
	version := map[string]any{
		"change": fresh.Change, "step": fresh.Step, "attempt": fresh.Attempt, "post": fresh.Post,
		"scopeId": c.scopeID, "reason": reason,
	}
	accepted := readGate(t, c.callScoped(t, "gate/accept", version))
	require.Equal(t, gate.StateAccepted, accepted.State)
	require.Equal(t, fresh.Post, accepted.Post)
	c.send(t, "repeat", "gate/accept", version)
	c.response(t, "repeat").failure(t, -32001, "gate-conflict")
	saved := readGate(t, sdd.run(t, "gate", "show", fresh.Change, fresh.Step, "--json"))
	require.Equal(t, accepted, saved)
	text, err = os.ReadFile(report)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(text), " — accepted\n"))
	require.Contains(t, string(text), reason)
}

func TestServeSubprocessRunFailureEnvelopes(t *testing.T) {
	root := runnableProject(t)
	installHeldPi(t)
	agent := newHeldPi(t)
	agent.release(t)
	sdd := newSubprocessSDD(t, root)
	client := sdd.connect(t, append(agent.env(), "SDD_TEST_PI_FAIL=yes"))
	client.bindScope(t)
	client.send(t, "refused", "apply", map[string]string{"change": "missing", "agent": "pi", "scopeId": client.scopeID})
	refused := client.response(t, "refused")
	refused.failure(t, wire.CodeOperationFailed, "")
	require.Equal(t, CodeNotFound, refused.Error.Data.SDDCode)
	require.JSONEq(t, `{"schema":1,"runs":[]}`, string(client.callScoped(t, "run/list", nil)))

	body := client.callScoped(t, "step/run", map[string]string{
		"change": "demo", "step": "1", "agent": "pi", "scopeId": client.scopeID,
	})
	var result struct {
		Run     json.RawMessage `json:"run"`
		SDDCode int             `json:"sddCode"`
	}
	require.NoError(t, json.Unmarshal(body, &result))
	require.Equal(t, CodeRunFailed, result.SDDCode)
	var doc subprocessRunDoc
	require.NoError(t, json.Unmarshal(result.Run, &doc))
	require.Equal(t, gate.RunFailed, doc.Run.State)
	require.NotEmpty(t, doc.Run.ID)
	shown := client.callScoped(t, "run/show", map[string]string{"id": doc.Run.ID})
	require.JSONEq(t, string(result.Run), string(shown))
	client.close(t)
}

func TestServeSubprocessApplyAndRunList(t *testing.T) {
	root, _ := chainCLIProject(t)
	vcstest.Commit(t, root, map[string]string{
		"openspec/changes/demo/tasks.md":    openTasks,
		"openspec/changes/demo/proposal.md": "## Mode\n\ninteractive\n",
	})
	sdd := newSubprocessSDD(t, root)
	proc := sdd.start(t, nil, "chain", "run", "mail/search", "--agent", "pi", "--json")
	out := proc.commandOutput(t, chains.CodeBlocked)
	chain := chainJSON(t, root, string(out))
	require.Len(t, chain, 1)
	require.NotEmpty(t, chain[0].ID)

	installHeldPi(t)
	agent := newHeldPi(t)
	agent.release(t)
	client := sdd.connect(t, agent.env())
	client.bindScope(t)
	var applied subprocessRunResult
	result := client.callScoped(
		t,
		"apply",
		map[string]string{"change": "demo", "agent": "pi", "scopeId": client.scopeID},
	)
	require.NoError(t, json.Unmarshal(result, &applied))
	require.Equal(t, CodeGatePending, applied.SDDCode)
	step := applied.Run.Run
	require.NotEmpty(t, step.ID)
	require.True(t, step.Pending)
	require.Equal(t, gate.RunPending, step.State)
	var listed struct {
		Schema int                   `json:"schema"`
		Runs   []observe.RunProgress `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(client.callScoped(t, "run/list", nil), &listed))
	require.Equal(t, 1, listed.Schema)
	require.Len(t, listed.Runs, 2)
	require.Less(t, listed.Runs[0].ID, listed.Runs[1].ID)
	require.Contains(t, listed.Runs, observe.RunProgress{
		ID: step.ID, Kind: "step", Phase: string(step.Phase), State: string(step.State),
	})
	chainRun := client.callScoped(t, "run/show", map[string]string{"id": chain[0].ID})
	require.JSONEq(t, string(sdd.run(t, "run", "show", chain[0].ID, "--json")), string(chainRun))
	var chainPhase struct {
		Chains []struct {
			Phase string `json:"phase"`
		} `json:"chains"`
	}
	require.NoError(t, json.Unmarshal(chainRun, &chainPhase))
	require.Len(t, chainPhase.Chains, 1)
	require.Contains(t, listed.Runs, observe.RunProgress{
		ID: chain[0].ID, Kind: "chain", Phase: chainPhase.Chains[0].Phase, State: chain[0].State,
	})
	checkRefineAndRollback(t, sdd, client, step.Post)
	client.close(t)
}

func checkRefineAndRollback(t *testing.T, sdd subprocessSDD, c *subprocessRPC, post string) {
	t.Helper()
	g := readGate(t, c.callScoped(t, "gate/list", map[string]string{"change": "demo"}))
	require.Equal(t, "1", g.Step)
	require.Equal(t, post, g.Post)
	require.NotEmpty(t, g.Post)
	comment := gate.Comment{File: "a.txt", Line: 1, Text: "Уточнить результат"}
	commentDoc := c.callScoped(t, "gate/comment", map[string]any{
		"change": g.Change, "step": g.Step, "attempt": g.Attempt, "post": g.Post, "scopeId": c.scopeID,
		"file": comment.File, "line": comment.Line, "text": comment.Text,
	})
	require.Equal(t, []gate.Comment{comment}, readGate(t, commentDoc).Comments)
	refinedDoc := c.callScoped(t, "gate/refine", map[string]any{
		"change": g.Change, "step": g.Step, "attempt": g.Attempt, "post": g.Post, "scopeId": c.scopeID,
		"kind": "code",
	})
	refined := readGate(t, refinedDoc)
	require.Equal(t, gate.StateRefined, refined.State)
	require.Equal(t, gate.RefineCode, refined.Refine)
	worktree := fixtureChangeWorktree(sdd.root, "demo")
	require.NoFileExists(t, filepath.Join(worktree, "a.txt"))

	sdd.run(t, "step", "start", g.Change, g.Step)
	vcstest.Write(t, worktree, map[string]string{"a.txt": "неудачная правка\n"})
	sdd.run(t, "step", "finish", g.Change, g.Step)
	addr := map[string]string{"change": g.Change, "step": g.Step}
	pending := readGate(t, c.callScoped(t, "gate/show", addr))
	require.Equal(t, g.Attempt+1, pending.Attempt)
	comment.From = g.Attempt
	require.Equal(t, []gate.Comment{comment}, pending.Comments)
	rolledBackDoc := c.callScoped(t, "gate/rollback", map[string]any{
		"change": pending.Change, "step": pending.Step, "attempt": pending.Attempt, "post": pending.Post,
		"scopeId": c.scopeID,
	})
	require.Equal(t, gate.StateRolledBack, readGate(t, rolledBackDoc).State)
	require.NoFileExists(t, filepath.Join(worktree, "a.txt"))
	require.JSONEq(t, string(rolledBackDoc), string(c.callScoped(t, "gate/show", addr)))
}

func TestServeSubprocessNestedProjectScope(t *testing.T) {
	const (
		projectPath = "projects/messages"
		otherPath   = "projects/feed"
		changePath  = "openspec/changes/search"
		sharedFile  = "libs/shared.txt"
		otherFile   = otherPath + "/notes.txt"
	)
	repo := vcstest.Init(t, map[string]string{
		projectPath + "/" + changePath + "/tasks.md":    openTasks,
		projectPath + "/" + changePath + "/proposal.md": "## Mode\n\ninteractive\n",
		otherPath + "/" + changePath + "/tasks.md":      openTasks,
		otherPath + "/" + changePath + "/proposal.md":   "## Mode\n\ninteractive\n",
		projectPath + "/sdd.yaml":                       "checks:\n  fast:\n    - { name: smoke, run: 'true' }\n",
		otherPath + "/sdd.yaml":                         "checks:\n  fast:\n    - { name: smoke, run: 'true' }\n",
		sharedFile:                                      "общая библиотека\n",
		otherFile:                                       "исходный файл соседнего проекта\n",
	})
	installHeldPi(t)
	localAgent, otherAgent := newHeldPi(t), newHeldPi(t)
	root := filepath.Join(repo, projectPath)
	otherRoot := filepath.Join(repo, otherPath)
	client := newSubprocessSDD(t, root).connect(t, localAgent.env())
	project := client.bindScope(t)
	require.Equal(t, root, project.Root)
	require.Equal(t, repo, project.GitRoot)
	require.Equal(t, projectPath, project.ProjectPath)
	client.event(t, initialObservation)

	otherSDD := newSubprocessSDD(t, otherRoot)
	otherAgent.release(t)
	otherProc := otherSDD.start(t, otherAgent.env(), "step", "run", "search", "1", "--agent", "pi", "--json")
	otherBody := otherProc.commandOutput(t, CodeGatePending)
	var otherRun subprocessRunDoc
	require.NoError(t, json.Unmarshal(otherBody, &otherRun))
	require.NotEmpty(t, otherRun.Run.ID)
	require.NotEmpty(t, otherRun.Run.Post)
	require.JSONEq(t, `{"schema":1,"runs":[]}`, string(client.callScoped(t, "run/list", nil)))
	var gates struct {
		Gates []subprocessGate `json:"gates"`
	}
	require.NoError(t, json.Unmarshal(client.callScoped(t, "gate/list", nil), &gates))
	require.Empty(t, gates.Gates)
	client.send(t, "foreign", "run/show", map[string]string{"id": otherRun.Run.ID})
	foreign := client.response(t, "foreign")
	foreign.failure(t, wire.CodeOperationFailed, "")
	require.Equal(t, CodeNotFound, foreign.Error.Data.SDDCode)

	client.send(t, "running", "step/run", map[string]string{
		"change": "search", "step": "1", "agent": "pi", "scopeId": client.scopeID,
	})
	localAgent.pid(t)
	active := waitForActiveRun(t, client, otherRun.Run.ID)
	worktree := filepath.Join(fixtureScopePath(repo, projectPath), "wt", "search")
	vcstest.Write(t, worktree, map[string]string{sharedFile: "новая библиотека\n", otherFile: "новый соседний файл\n"})
	localAgent.release(t)
	var finished subprocessRunResult
	require.NoError(t, json.Unmarshal(client.scopedPayload(t, client.response(t, "running").success(t)), &finished))
	require.Equal(t, CodeGatePending, finished.SDDCode)
	require.Equal(t, active.ID, finished.Run.Run.ID)

	var listed struct {
		Runs []observe.RunProgress `json:"runs"`
	}
	require.NoError(t, json.Unmarshal(client.callScoped(t, "run/list", nil), &listed))
	require.Len(t, listed.Runs, 1)
	require.Equal(t, active.ID, listed.Runs[0].ID)
	addr := map[string]string{"change": "search", "step": "1"}
	g := readGate(t, client.callScoped(t, "gate/show", addr))
	require.Equal(t, g, readGate(t, client.callScoped(t, "gate/list", nil)))
	require.Equal(t, finished.Run.Run.Post, g.Post)
	require.NotEqual(t, otherRun.Run.Post, g.Post)
	waitForPendingGate(t, client, g)
	files := make([]string, 0, len(g.Files))
	for _, f := range g.Files {
		files = append(files, f.Path)
	}
	require.ElementsMatch(t, []string{projectPath + "/a.txt", sharedFile, otherFile}, files)

	accepted := readGate(t, client.callScoped(t, "gate/accept", map[string]any{
		"change": g.Change, "step": g.Step, "attempt": g.Attempt, "post": g.Post, "scopeId": client.scopeID,
	}))
	require.Equal(t, gate.StateAccepted, accepted.State)
	require.FileExists(t, filepath.Join(worktree, projectPath, changePath, "report.md"))
	require.NoFileExists(t, filepath.Join(worktree, otherPath, changePath, "report.md"))
	otherGate := readGate(t, otherSDD.run(t, "gate", "show", "search", "1", "--json"))
	require.Equal(t, gate.StatePending, otherGate.State)
	require.Equal(t, otherRun.Run.Post, otherGate.Post)
	client.close(t)
	for _, msg := range client.events {
		require.NotContains(t, string(msg.Params), otherRun.Run.Post)
		require.NotContains(t, string(msg.Params), otherRun.Run.ID)
	}
}

func TestServeSubprocessKeepsSelectedArtifactsAfterAliasChange(t *testing.T) {
	tasks := "## 1. Шаг\n\n- [ ] 1.1 задача\n"
	repo := vcstest.Init(t, map[string]string{
		"messages/openspec/changes/message-search/tasks.md": tasks,
		"feed/openspec/changes/feed-search/tasks.md":        tasks,
		"messages/features/mail/context.md":                 "Функция сообщений\n",
		"feed/features/subscriptions/context.md":            "Функция подписок\n",
	})
	alias := filepath.Join(repo, "selected")
	require.NoError(t, os.Symlink("messages", alias))
	client := newSubprocessSDD(t, alias).connect(t, nil)
	client.event(t, initialObservation)
	require.NoError(t, os.Remove(alias))
	require.NoError(t, os.Symlink("feed", alias))

	client.send(t, "context", "project/context", nil)
	got := client.response(t, "context")
	require.Equal(t, wire.CodeScopeConflict, got.Error.Code)
	for _, tc := range []struct{ method, own, peer string }{
		{"status", `"message-search"`, `"feed-search"`},
		{"feature/status", `"mail"`, `"subscriptions"`},
	} {
		body := client.call(t, tc.method, nil)
		require.Contains(t, string(body), tc.own)
		require.NotContains(t, string(body), tc.peer)
		var doc struct {
			Root string `json:"root"`
		}
		require.NoError(t, json.Unmarshal(body, &doc))
		require.Equal(t, alias, doc.Root)
	}
	client.close(t)
}

func TestServeSubprocessFrameExit(t *testing.T) {
	for _, tt := range []struct {
		name, data string
		code       int
	}{
		{name: "EOF", code: CodeOK},
		{name: "усечённый заголовок", data: "Content-Length: 5\r\n", code: CodeIOError},
		{name: "усечённое тело", data: "Content-Length: 5\r\n\r\n{}", code: CodeIOError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sdd := newSubprocessSDD(t, runnableProject(t))
			client := sdd.connect(t, nil)
			if tt.data != "" {
				_, err := io.WriteString(client.stdin, tt.data)
				require.NoError(t, err)
			}
			require.NoError(t, client.stdin.Close())
			client.wait(t, tt.code)
			_, err := client.frames.Read()
			require.ErrorIs(t, err, io.EOF)
		})
	}
}

func TestServeSubprocessInterruptsOwnedRun(t *testing.T) {
	for _, tt := range []struct {
		name string
		stop func(*testing.T, *subprocessRPC)
		code int
	}{
		{name: "EOF", code: CodeOK, stop: func(t *testing.T, c *subprocessRPC) {
			require.NoError(t, c.stdin.Close())
		}},
		{name: "SIGTERM", code: CodeOK, stop: func(t *testing.T, c *subprocessRPC) {
			require.NoError(t, c.cmd.Process.Signal(syscall.SIGTERM))
		}},
		{name: "заполненный stdout", code: CodeOK, stop: stopWithBlockedOutput},
		{name: "потерянный stdout", code: CodeIOError, stop: func(t *testing.T, c *subprocessRPC) {
			require.NoError(t, c.stdout.Close())
			c.send(t, "trigger-write", "run/list", nil)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := runnableProject(t)
			if tt.name == "заполненный stdout" {
				vcstest.Write(t, root, map[string]string{
					"features/search/context.md": strings.Repeat("x", 2<<20),
					"features/search/tasks.md":   "- [ ] demo - Поиск deps: none\n",
				})
			}
			vcstest.Commit(t, root, map[string]string{
				"openspec/changes/other/tasks.md":    openTasks,
				"openspec/changes/other/proposal.md": "## Mode\n\ninteractive\n",
			})
			installHeldPi(t)
			owned, other := newHeldPi(t), newHeldPi(t)
			sdd := newSubprocessSDD(t, root)
			external := sdd.start(t, other.env(), "step", "run", "other", "1", "--agent", "pi", "--json")
			otherPID := other.pid(t)
			client := sdd.connect(t, owned.env())
			client.bindScope(t)
			var initial struct {
				Runs []observe.RunProgress `json:"runs"`
			}
			require.NoError(t, json.Unmarshal(client.callScoped(t, "run/list", nil), &initial))
			require.Len(t, initial.Runs, 1)
			otherID := initial.Runs[0].ID
			require.NotEmpty(t, otherID)
			client.event(t, initialObservation)

			client.send(t, "running", "step/run", map[string]string{
				"change": "demo", "step": "1", "agent": "pi", "scopeId": client.scopeID,
			})
			ownedPID := owned.pid(t)
			active := waitForActiveRun(t, client, otherID)
			if tt.name == "EOF" {
				assertReadableWithGateWaiters(t, client, active.ID)
			}
			tt.stop(t, client)
			client.wait(t, tt.code)
			require.ErrorIs(t, syscall.Kill(ownedPID, 0), syscall.ESRCH, "исполнитель остался после выхода sdd")
			require.NoError(t, syscall.Kill(otherPID, 0), "сторонний исполнитель был остановлен")

			reconnected := sdd.connect(t, nil)
			reconnected.bindScope(t)
			assertInterruptedRun(t, reconnected, active.ID)
			activeOutside := sdd.run(t, "run", "show", otherID, "--json")
			var doc subprocessRunDoc
			require.NoError(t, json.Unmarshal(activeOutside, &doc))
			require.Equal(t, gate.RunRunning, doc.Run.State)
			require.Equal(t, gate.PhaseAgent, doc.Run.Phase)
			other.release(t)
			external.wait(t, CodeGatePending)
			reconnected.close(t)
		})
	}
}

func stopWithBlockedOutput(t *testing.T, c *subprocessRPC) {
	t.Helper()
	c.send(t, "big", "feature/status", map[string]string{"name": "search"})
	c.readDeadline(t)
	r := bufio.NewReader(c.stdout)
	for {
		header, err := r.ReadString('\n')
		require.NoError(t, err)
		size, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(header, "Content-Length: ")))
		require.NoError(t, err)
		separator, err := r.ReadString('\n')
		require.NoError(t, err)
		require.Equal(t, "\r\n", separator)
		if size > 1<<20 {
			break
		}
		_, err = io.CopyN(io.Discard, r, int64(size))
		require.NoError(t, err)
	}
	// The response body won't fit in the pipe. Leave the pipe open without reading the body.
	require.NoError(t, c.cmd.Process.Signal(syscall.SIGTERM))
}

func assertReadableWithGateWaiters(t *testing.T, c *subprocessRPC, id string) {
	t.Helper()
	version := map[string]any{
		"change": "demo", "step": "1", "attempt": 1, "post": "старый снимок", "scopeId": c.scopeID,
	}
	c.send(t, "gate-one", "gate/accept", version)
	c.send(t, "gate-two", "gate/accept", version)
	c.send(t, "gate-extra", "gate/accept", version)
	c.response(t, "gate-extra").failure(t, wire.CodeBusy, "busy")
	var doc subprocessRunDoc
	require.NoError(t, json.Unmarshal(c.callScoped(t, "run/show", map[string]string{"id": id}), &doc))
	require.Equal(t, id, doc.Run.ID)
	require.Equal(t, gate.RunRunning, doc.Run.State)
}

func assertInterruptedRun(t *testing.T, c *subprocessRPC, id string) {
	t.Helper()
	var doc subprocessRunDoc
	require.NoError(t, json.Unmarshal(c.callScoped(t, "run/show", map[string]string{"id": id}), &doc))
	require.Equal(t, id, doc.Run.ID)
	require.Equal(t, gate.RunInterrupted, doc.Run.State)
	require.Equal(t, gate.PhaseDone, doc.Run.Phase)
	require.True(t, doc.Run.Pending)
	require.NotEmpty(t, doc.Run.Post)
	g := readGate(t, c.callScoped(t, "gate/list", map[string]string{"change": "demo"}))
	require.Equal(t, gate.StatePending, g.State)
	require.Equal(t, doc.Run.Post, g.Post)
}
