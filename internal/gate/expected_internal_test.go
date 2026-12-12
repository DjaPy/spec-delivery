package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func TestCompetingExpectedAccepts(t *testing.T) {
	const overlap = 100 * time.Millisecond
	file, initial, edited := "a.go", "package a\n", "package a // правка\n"
	main := vcstest.Init(t, map[string]string{
		"openspec/changes/demo/tasks.md": "## 1. Шаг\n\n- [ ] 1.1 задача\n",
		file:                             initial,
	})
	first, err := Open(t.Context(), main)
	require.NoError(t, err)
	running, err := first.Start(t.Context(), "demo", "1")
	require.NoError(t, err)
	vcstest.Write(t, running.Worktree, map[string]string{file: edited})
	finished, err := first.Finish(t.Context(), "demo", "1")
	require.NoError(t, err)
	second, err := Open(t.Context(), main)
	require.NoError(t, err)
	expected := ExpectedVersion{Attempt: finished.Attempt.Number, Post: finished.Attempt.Post}

	locked := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	first.now = func() time.Time {
		close(locked)
		<-release
		return time.Now().UTC().Truncate(time.Second)
	}
	firstDone := make(chan error, 1)
	go func() {
		_, acceptErr := first.DecideExpected(t.Context(), "demo", "1", expected, StateAccepted, "", "первая приёмка")
		firstDone <- acceptErr
	}()
	select {
	case <-locked:
	case acceptErr := <-firstDone:
		t.Fatalf("первая приёмка не дошла до решения: %v", acceptErr)
	}

	secondDone := make(chan error, 1)
	go func() {
		_, acceptErr := second.DecideExpected(t.Context(), "demo", "1", expected, StateAccepted, "", "вторая приёмка")
		secondDone <- acceptErr
	}()
	_, err = second.DecideWithReason(t.Context(), "demo", "1", StateAccepted, "", "приёмка CLI")
	require.ErrorIs(t, err, ErrBusy)
	_, err = second.Comment(t.Context(), "demo", "1", file, 1, "комментарий CLI")
	require.ErrorIs(t, err, ErrBusy)

	// The first acceptance still holds the lock. The comment tied to a gate
	// version waits until its context expires; the second acceptance must not
	// return ErrBusy.
	ctx, cancel := context.WithTimeout(t.Context(), overlap)
	defer cancel()
	_, err = second.CommentExpected(ctx, "demo", "1", expected, file, 1, "отменённый комментарий")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case acceptErr := <-secondDone:
		t.Fatalf("вторая приёмка завершилась до освобождения замка: %v", acceptErr)
	default:
	}
	close(release)

	require.NoError(t, <-firstDone)
	require.ErrorIs(t, <-secondDone, ErrConflict)
	view, err := second.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	assert.Equal(t, StateAccepted, view.Attempt.State)
	assert.Equal(t, "первая приёмка", view.Attempt.Reason)
	assert.Empty(t, view.Comments)
	reportPath := filepath.Join(running.Worktree, filepath.FromSlash(first.reportPath("demo")))
	report, err := os.ReadFile(reportPath)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(report), "попытка 1\n"))
	assert.Contains(t, string(report), "первая приёмка")
	assert.NotContains(t, string(report), "вторая приёмка")
	data, err := os.ReadFile(filepath.Join(running.Worktree, file))
	require.NoError(t, err)
	assert.Equal(t, edited, string(data))
}
