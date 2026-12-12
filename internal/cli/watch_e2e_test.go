package cli

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/observe"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

type watchLine struct {
	Schema int             `json:"schema"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func readWatchLine(t *testing.T, p *liveSDD, scanner *bufio.Scanner) watchLine {
	t.Helper()
	p.readDeadline(t)
	require.True(t, scanner.Scan(), "нет строки watch: %v", scanner.Err())
	var line watchLine
	require.NoError(t, json.Unmarshal(scanner.Bytes(), &line), "watch: %s", scanner.Text())
	require.Equal(t, 1, line.Schema)
	require.NotEmpty(t, line.Method)
	require.NotEmpty(t, line.Params)
	return line
}

func TestWatchSubprocessJSONLines(t *testing.T) {
	root := runnableProject(t)
	sdd := newSubprocessSDD(t, root)
	before := watchProjectFiles(t, root)
	watch := sdd.start(t, nil, "watch", "--json")
	lines := bufio.NewScanner(watch.stdout)
	initial := readWatchLine(t, watch, lines)
	require.Equal(t, "state/changed", initial.Method)
	require.JSONEq(t, `{"initial":true}`, string(initial.Params))
	require.Equal(t, before, watchProjectFiles(t, root))

	sdd.run(t, "step", "start", "demo", "1")
	worktree := filepath.Join(root, ".sdd", "wt", "demo")
	var previous subprocessGate
	for _, text := range []string{"результат\n", "новая версия результата\n"} {
		vcstest.Write(t, worktree, map[string]string{"a.txt": text})
		sdd.run(t, "step", "finish", "demo", "1")
		current := readGate(t, sdd.run(t, "gate", "show", "demo", "1", "--json"))
		require.Equal(t, gate.StatePending, current.State)
		require.Equal(t, 1, current.Attempt)
		require.NotEmpty(t, current.Post)
		require.NotEqual(t, previous.Post, current.Post)
		before = watchProjectFiles(t, root)
		readWatchPending(t, watch, lines, current)
		require.Equal(t, before, watchProjectFiles(t, root))
		previous = current
	}

	require.NoError(t, watch.cmd.Process.Signal(syscall.SIGTERM))
	watch.wait(t, CodeOK)
	for lines.Scan() {
		var event watchLine
		require.NoError(t, json.Unmarshal(lines.Bytes(), &event))
		require.Equal(t, 1, event.Schema)
		require.NotEqual(t, "gate/pending", event.Method, "неизменный гейт опубликован повторно")
	}
	require.NoError(t, lines.Err())
	require.Equal(t, before, watchProjectFiles(t, root))
}

func readWatchPending(t *testing.T, p *liveSDD, scanner *bufio.Scanner, g subprocessGate) {
	t.Helper()
	changed := false
	for {
		line := readWatchLine(t, p, scanner)
		switch line.Method {
		case "state/changed":
			require.JSONEq(t, `{"initial":false}`, string(line.Params))
			changed = true
		case "gate/pending":
			var event observe.GatePending
			require.NoError(t, json.Unmarshal(line.Params, &event))
			require.True(t, changed, "гейт должен сопровождаться событием изменения состояния")
			want := observe.GatePending{Change: g.Change, Step: g.Step, Attempt: g.Attempt, Post: g.Post}
			require.Equal(t, want, event)
			return
		default:
			t.Fatalf("неожиданное событие: %+v", line)
		}
	}
}

func TestWatchSubprocessText(t *testing.T) {
	sdd := newSubprocessSDD(t, runnableProject(t))
	watch := sdd.start(t, nil, "watch")
	lines := bufio.NewScanner(watch.stdout)
	watch.readDeadline(t)
	require.True(t, lines.Scan(), "нет первой строки watch: %v", lines.Err())
	require.Equal(t, "наблюдение начато", lines.Text())
	require.NoError(t, watch.cmd.Process.Signal(syscall.SIGTERM))
	watch.wait(t, CodeOK)
}

// watchProjectFiles captures the tree and file contents, including records,
// snapshots, and Git refs, because git status misses changes inside .sdd.
func watchProjectFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		require.NoError(t, walkErr)
		switch {
		case entry.IsDir():
			files[path] = "dir"
		case entry.Type().IsRegular():
			data, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			files[path] = "file:" + string(data)
		case entry.Type() == fs.ModeSymlink:
			target, linkErr := os.Readlink(path)
			require.NoError(t, linkErr)
			files[path] = "link:" + target
		}
		return nil
	})
	require.NoError(t, err)
	return files
}
