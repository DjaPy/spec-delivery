package gate

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteAtomicRespectsUmask(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)

	err = writeAtomic(root, "gate.yaml", []byte("state: pending\n"))

	require.NoError(t, err)
	info, err := os.Stat(filepath.Join(dir, "gate.yaml"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
