package gate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/project"
)

type failingYAML struct{}

func (failingYAML) MarshalYAML() (any, error) {
	return nil, errors.New("сбой кодирования")
}

func TestWriteYAMLKeepsOldContentOnFailure(t *testing.T) {
	w := Workspace{state: t.TempDir()}
	file := filepath.Join("gates", "demo", "1", "gate.yaml")
	attempt := Attempt{Number: 1, State: StateRunning, Pre: strings.Repeat("a", 40)}
	old := Gate{Change: "demo", Step: "1", Heading: "1. Шаг", Attempts: []Attempt{attempt}}
	require.NoError(t, w.writeYAML(file, old))

	err := w.writeYAML(file, failingYAML{})

	require.Error(t, err)
	got, err := w.load("demo", "1")
	require.NoError(t, err)
	assert.Equal(t, old, got)
}

func TestWriteAtomicCleansUpWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "gate.yaml")
	require.NoError(t, os.MkdirAll(filepath.Join(target, "busy"), 0o755))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()

	err = writeAtomic(root, "gate.yaml", []byte("state: pending\n"))

	require.Error(t, err)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "временный файл не остался")
	assert.DirExists(t, filepath.Join(target, "busy"))
}

func TestLoadRejectsTamperedGate(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{name: "хеш как опция git", yaml: "attempts:\n- number: 1\n  state: pending\n  pre: --output=/tmp/x\n"},
		{
			name: "неизвестное состояние",
			yaml: "attempts:\n- number: 1\n  state: \"pending\\e]0;x\\a\"\n  pre: " + strings.Repeat("a", 40) + "\n",
		},
		{
			name: "неизвестный вид правки",
			yaml: "attempts:\n- number: 1\n  state: refined\n  refine: style\n  pre: " + strings.Repeat("a", 40) + "\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := Workspace{state: t.TempDir()}
			file := filepath.Join(w.state, "gates", "demo", "1", "gate.yaml")
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
			require.NoError(t, os.WriteFile(file, []byte(tc.yaml), 0o600))

			_, err := w.load("demo", "1")

			var readErr project.ReadError
			require.ErrorAs(t, err, &readErr)
			assert.True(t, strings.HasPrefix(err.Error(), "состояние гейта испорчено: "), err.Error())
		})
	}
}

func TestLoadTakesNamesFromPath(t *testing.T) {
	w := Workspace{state: t.TempDir()}
	file := filepath.Join(w.state, "gates", "demo", "1", "gate.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	tampered := "change: ../../outside\nstep: ../escaped\nattempts:\n- number: 1\n  state: running\n  pre: " +
		strings.Repeat("a", 40) + "\n"
	require.NoError(t, os.WriteFile(file, []byte(tampered), 0o600))

	g, err := w.load("demo", "1")
	require.NoError(t, err)
	require.NoError(t, w.save(g))

	assert.Equal(t, "demo", g.Change)
	assert.Equal(t, "1", g.Step)
	assert.NoDirExists(t, filepath.Join(filepath.Dir(w.state), "escaped"))
}

func TestLockIsExclusive(t *testing.T) {
	w := Workspace{state: t.TempDir()}
	unlock, err := w.lock("demo")
	require.NoError(t, err)

	_, err = w.lock("demo")
	require.ErrorIs(t, err, ErrBusy)

	unlock()
	again, err := w.lock("demo")
	require.NoError(t, err)
	again()
}
