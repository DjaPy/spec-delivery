package cli

import (
	"bytes"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/serve/wire"
)

func frame(body string) []byte {
	return []byte("Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body)
}

// TestServeCleanEOF checks that serve --stdio answers initialize and exits with code 0 on a clean EOF.
func TestServeCleanEOF(t *testing.T) {
	root := gitProject(t, "## 1. Шаг\n\n- [ ] 1.1 задача\n")

	var stdin, stdout, stderr bytes.Buffer
	stdin.Write(frame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocol":1}}`))

	cmd := NewRoot("test")
	cmd.SetIn(&stdin)
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"serve", "--stdio", "--root", root})
	err := cmd.Execute()
	require.NoError(t, err)

	r := wire.NewReader(&stdout)
	body, readErr := r.Read()
	require.NoError(t, readErr)
	require.Contains(t, string(body), `"protocol":1`)
	require.Contains(t, string(body), root)
}

// TestServeRequiresStdio checks that omitting --stdio is a usage error.
func TestServeRequiresStdio(t *testing.T) {
	root := fixture(t, map[string]string{"demo": "## 1. Шаг\n\n- [ ] 1.1 задача\n"})
	_, code, _ := exec(t, "serve", "--root", root)
	require.Equal(t, CodeUsage, code)
}
