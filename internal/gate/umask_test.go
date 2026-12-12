package gate

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsureStatePermissions(t *testing.T) {
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)

	cases := []struct {
		name     string
		existing os.FileMode
		want     os.FileMode
	}{
		{name: "новый каталог доступен только владельцу", want: 0o700},
		{name: "права существующего каталога сохраняются", existing: 0o750, want: 0o750},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := Workspace{state: filepath.Join(t.TempDir(), StateDir)}
			if tc.existing != 0 {
				require.NoError(t, os.Mkdir(w.state, tc.existing))
			}

			require.NoError(t, w.ensureState())

			info, err := os.Stat(w.state)
			require.NoError(t, err)
			assert.Equal(t, tc.want, info.Mode().Perm())
			assert.FileExists(t, filepath.Join(w.state, ignoreFile))
		})
	}
}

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
