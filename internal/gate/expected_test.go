package gate_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
)

func shownVersion(view gate.View) gate.ExpectedVersion {
	return gate.ExpectedVersion{Attempt: view.Attempt.Number, Post: view.Attempt.Post}
}

func TestExpectedVersionMatches(t *testing.T) {
	f := newPending(t)
	original, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	expected := shownVersion(original)

	commented, err := f.ws.CommentExpected(t.Context(), "demo", "1", expected, "a.go", 1, "заметка")
	require.NoError(t, err)
	require.Len(t, commented.Comments, 1)
	assert.Equal(t, "заметка", commented.Comments[0].Text)

	accepted, err := f.ws.DecideExpected(t.Context(), "demo", "1", expected, gate.StateAccepted, "", "проверка версии")
	require.NoError(t, err)
	assert.Equal(t, gate.StateAccepted, accepted.Attempt.State)
}

func TestExpectedVersionConflictKeepsState(t *testing.T) {
	for _, tc := range []struct {
		name       string
		newAttempt bool
	}{
		{name: "повторный finish"},
		{name: "новая попытка", newAttempt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPending(t)
			original, err := f.ws.Show(t.Context(), "demo", "1")
			require.NoError(t, err)
			if tc.newAttempt {
				_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateRolledBack, "")
				require.NoError(t, err)
				_, err = f.ws.Start(t.Context(), "demo", "1")
				require.NoError(t, err)
			}
			report := "openspec/changes/demo/report.md"
			files := map[string]string{"a.go": "package a // сохранённая правка\n", report: "# Отчёт\n"}
			f.write(t, files)
			finished, err := f.ws.Finish(t.Context(), "demo", "1")
			require.NoError(t, err)
			expected := shownVersion(original)
			require.NotEqual(t, original.Attempt.Post, finished.Attempt.Post)
			if tc.newAttempt {
				require.Equal(t, original.Attempt.Number+1, finished.Attempt.Number)
				// Isolate the attempt number as the cause of the conflict by matching post.
				expected.Post = finished.Attempt.Post
			} else {
				require.Equal(t, original.Attempt.Number, finished.Attempt.Number)
			}
			before, err := f.ws.Comment(t.Context(), "demo", "1", "a.go", 1, "сохранённый комментарий")
			require.NoError(t, err)

			_, err = f.ws.DecideExpected(t.Context(), "demo", "1", expected, gate.StateRolledBack, "", "")
			require.ErrorIs(t, err, gate.ErrConflict)
			_, err = f.ws.CommentExpected(t.Context(), "demo", "1", expected, "a.go", 1, "устаревший комментарий")
			require.ErrorIs(t, err, gate.ErrConflict)

			after, err := f.ws.Show(t.Context(), "demo", "1")
			require.NoError(t, err)
			assert.Equal(t, before, after)
			for file, content := range files {
				assert.Equal(t, content, f.read(t, file))
			}
		})
	}
}

func TestCommentCLIAllowsInterruptedFinish(t *testing.T) {
	f := newPending(t)
	before, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	f.write(t, map[string]string{"a.go": "package a // ещё правка\n"})
	unlock := lockStepDir(t, f)
	_, finishErr := f.ws.Finish(t.Context(), "demo", "1")
	unlock()
	require.Error(t, finishErr)
	interrupted, err := f.ws.Show(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.NotEqual(t, before.Attempt.Post, interrupted.Attempt.Post)
	stored, err := f.ws.ShowStored(t.Context(), "demo", "1")
	require.NoError(t, err)
	require.Equal(t, before.Attempt.Post, stored.Attempt.Post)
	require.Equal(t, before.Files, stored.Files)
	listed, err := f.ws.ListStored(t.Context(), []string{"demo"})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, stored, listed[0])

	_, err = f.ws.Decide(t.Context(), "demo", "1", gate.StateAccepted, "")
	require.ErrorIs(t, err, gate.ErrStaleFinish)
	_, err = f.ws.CommentExpected(
		t.Context(),
		"demo",
		"1",
		shownVersion(interrupted),
		"a.go",
		1,
		"версия ещё не сохранена",
	)
	require.ErrorIs(t, err, gate.ErrConflict)
	commented, err := f.ws.Comment(t.Context(), "demo", "1", "a.go", 1, "комментарий CLI")
	require.NoError(t, err)
	require.Len(t, commented.Comments, 1)
	assert.Equal(t, "комментарий CLI", commented.Comments[0].Text)
	assert.NoFileExists(t, filepath.Join(f.wt, "openspec", "changes", "demo", "report.md"))
}
