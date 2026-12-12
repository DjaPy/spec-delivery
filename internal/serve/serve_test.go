package serve_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/ops"
	"github.com/djapy/spec-delivery/internal/serve"
	"github.com/djapy/spec-delivery/internal/serve/wire"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func newRepo(t *testing.T) string {
	t.Helper()
	return vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
	})
}

func requestFrame(body string) []byte {
	return []byte("Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type response struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *wire.Error     `json:"error"`
}

func readResponses(t *testing.T, out *bytes.Buffer) []response {
	t.Helper()
	r := wire.NewReader(out)
	var responses []response
	for {
		frame, err := r.Read()
		if err == io.EOF {
			return responses
		}
		require.NoError(t, err)
		var resp response
		require.NoError(t, json.Unmarshal(frame, &resp))
		if len(resp.ID) != 0 {
			responses = append(responses, resp)
		}
	}
}

func run(t *testing.T, root string, frames ...string) []response {
	t.Helper()
	var stdin bytes.Buffer
	for _, f := range frames {
		stdin.Write(requestFrame(f))
	}
	var stdout bytes.Buffer
	srv := serve.New(root, &stdin, &stdout, discardLogger())
	require.NoError(t, srv.Start(context.Background()))
	return readResponses(t, &stdout)
}

type writeProbe struct {
	*io.PipeWriter
	began chan struct{}
}

func (w writeProbe) Write(p []byte) (int, error) {
	w.began <- struct{}{}
	n, err := w.PipeWriter.Write(p)
	if err != nil {
		return n, fmt.Errorf("тестовый поток: %w", err)
	}
	return n, nil
}

func TestCancelUnblocksWriteWithoutDeadline(t *testing.T) {
	root := t.TempDir()
	vcstest.Write(t, root, map[string]string{"openspec/.keep": ""})
	in := bytes.NewReader(requestFrame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`))
	r, w := io.Pipe()
	t.Cleanup(func() { _ = r.Close() })
	out := writeProbe{PipeWriter: w, began: make(chan struct{}, 2)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	server := serve.New(root, in, out, discardLogger())
	done := make(chan error, 1)
	go func() { done <- server.Start(ctx) }()

	header := bufio.NewReader(r)
	_, err := header.ReadString('\n')
	require.NoError(t, err)
	separator, err := header.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "\r\n", separator)
	<-out.began // The header has arrived; don't read any of the body.
	select {
	case <-out.began:
	case <-time.After(5 * time.Second):
		t.Fatal("запись тела не началась")
	}
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("отмена не разблокировала запись в открытый pipe")
	}
}

func TestInitializeAndStatus(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":2,"method":"status"}`,
	)
	require.Len(t, responses, 2)

	require.Equal(t, "1", string(responses[0].ID))
	require.Nil(t, responses[0].Error)
	var init struct {
		Protocol int      `json:"protocol"`
		Root     string   `json:"root"`
		Methods  []string `json:"methods"`
	}
	require.NoError(t, json.Unmarshal(responses[0].Result, &init))
	require.Equal(t, wire.ProtocolVersion, init.Protocol)
	require.Equal(t, root, init.Root)
	require.ElementsMatch(t, []string{
		"project/context", "status", "feature/status", "gate/list", "gate/show", "run/show", "run/list",
		"step/run", "apply", "gate/comment", "gate/accept", "gate/refine", "gate/rollback",
	}, init.Methods)

	require.Equal(t, "2", string(responses[1].ID))
	require.Nil(t, responses[1].Error)
	var status struct {
		Schema  int    `json:"schema"`
		Root    string `json:"root"`
		Changes []any  `json:"changes"`
	}
	require.NoError(t, json.Unmarshal(responses[1].Result, &status))
	require.Equal(t, 1, status.Schema)
	require.Equal(t, root, status.Root)
}

func TestNotificationGetsNoResponse(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root,
		`{"jsonrpc":"2.0","method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":1,"method":"status"}`,
	)
	// The server ignores the notification without an id and replies only to status.
	require.Len(t, responses, 1)
	require.Equal(t, "1", string(responses[0].ID))
}

func TestNotInitialized(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root, `{"jsonrpc":"2.0","id":1,"method":"status"}`)
	require.Len(t, responses, 1)
	require.NotNil(t, responses[0].Error)
	require.Equal(t, wire.CodeNotInitialized, responses[0].Error.Code)
	require.Equal(t, map[string]any{"kind": "not-initialized"}, responses[0].Error.Data)
}

func TestUnknownMethod(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":2,"method":"nope"}`,
	)
	require.Len(t, responses, 2)
	require.NotNil(t, responses[1].Error)
	require.Equal(t, wire.CodeMethodNotFound, responses[1].Error.Code)
}

func TestBadProtocolVersion(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":9}}`)
	require.Len(t, responses, 1)
	require.NotNil(t, responses[0].Error)
	require.Equal(t, wire.CodeInvalidParams, responses[0].Error.Code)
}

func TestBadRequestsKeepConnection(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root,
		`{bad json`,
		`[]`,
		`{"jsonrpc":"2.0","id":null,"method":"status"}`,
		`{"jsonrpc":"2.0","id":9007199254740993}`,
		`{"jsonrpc":"2.0","id":"версия","method":"initialize","params":{"protocol":2}}`,
	)
	want := []struct {
		id   string
		code int
	}{
		{"null", wire.CodeParseError},
		{"null", wire.CodeInvalidRequest},
		{"null", wire.CodeInvalidRequest},
		{"9007199254740993", wire.CodeInvalidRequest},
	}
	require.Len(t, responses, len(want)+1)
	for i, failure := range want {
		resp := responses[i]
		require.Equal(t, failure.id, string(resp.ID))
		require.NotNil(t, resp.Error)
		require.Equal(t, failure.code, resp.Error.Code)
	}
	require.Equal(t, `"версия"`, string(responses[4].ID))
	require.Nil(t, responses[4].Error)
}

func TestStatusWithoutGit(t *testing.T) {
	root := t.TempDir()
	vcstest.Write(t, root, map[string]string{"openspec/changes/demo/tasks.md": "## 1. Шаг\n"})
	responses := run(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":2,"method":"status"}`,
	)
	require.Len(t, responses, 2)
	require.Nil(t, responses[0].Error)
	require.Nil(t, responses[1].Error)
	require.Contains(t, string(responses[1].Result), `"demo"`)
}

func TestMutationsRejectWrongFields(t *testing.T) {
	root := newRepo(t)
	responses := run(
		t,
		root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":2,"method":"apply","params":{"change":"demo","step":"1","agent":"pi"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"gate/rollback","params":{"change":"demo","step":"1","attempt":1,"post":"P","reason":"R"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"gate/comment","params":{"change":"demo","step":"1","attempt":1,"post":"P","file":"a","line":1}}`,
		`{"jsonrpc":"2.0","id":5,"method":"apply","params":{"change":"demo","agent":"pi","timeout":""}}`,
	)
	require.Len(t, responses, 5)
	require.Nil(t, responses[0].Error)
	for _, resp := range responses[1:] {
		require.NotNil(t, resp.Error)
		require.Equal(t, wire.CodeInvalidParams, resp.Error.Code)
	}
}

func TestExplicitEmptySelection(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":2,"method":"status","params":{"change":""}}`,
		`{"jsonrpc":"2.0","id":3,"method":"gate/list","params":{"change":""}}`,
		`{"jsonrpc":"2.0","id":4,"method":"feature/status","params":{"name":""}}`,
	)
	require.Len(t, responses, 4)
	for _, resp := range responses[1:] {
		require.NotNil(t, resp.Error)
		require.Equal(t, wire.CodeOperationFailed, resp.Error.Code)
		require.Equal(t, map[string]any{"sddCode": float64(ops.CodeNotFound)}, resp.Error.Data)
	}
}

func TestOversizedResponseKeepsConnection(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"openspec/changes/demo/tasks.md": "## 1. Шаг\n"}
	for _, name := range []string{"one", "two", "three"} {
		files["features/"+name+"/context.md"] = strings.Repeat("x", 3<<20)
		files["features/"+name+"/tasks.md"] = "- [ ] demo - Пример deps: none\n"
	}
	vcstest.Write(t, root, files)
	responses := run(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":"big","method":"feature/status"}`,
		`{"jsonrpc":"2.0","id":3,"method":"status"}`,
	)
	require.Len(t, responses, 3)
	require.Equal(t, `"big"`, string(responses[1].ID))
	require.NotNil(t, responses[1].Error)
	require.Equal(t, wire.CodeInternalError, responses[1].Error.Code)
	require.Nil(t, responses[2].Error)
}

func TestGateShowWithoutAttempts(t *testing.T) {
	root := newRepo(t)
	responses := run(t, root,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":2}}`,
		`{"jsonrpc":"2.0","id":2,"method":"gate/show","params":{"change":"demo","step":"1"}}`,
	)
	require.Len(t, responses, 2)
	require.NotNil(t, responses[1].Error)
	require.Equal(t, wire.CodeOperationFailed, responses[1].Error.Code)
	require.Equal(t, map[string]any{"sddCode": float64(ops.CodeNotFound)}, responses[1].Error.Data)
}
