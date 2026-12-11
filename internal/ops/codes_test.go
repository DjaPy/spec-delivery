package ops

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/stepwork"
	"github.com/djapy/spec-delivery/internal/vcs"
)

func TestCodeMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"пусто", nil, CodeOK},
		{"нет корня", project.ErrNoRoot, CodeNoRoot},
		{"параметры", UsageError{Msg: "неверно"}, CodeUsage},
		{"имя не найдено", NotFoundError{Kind: "change", Name: "x"}, CodeNotFound},
		{"чтение", ErrRead, CodeReadError},
		{"чтение проекта", project.ReadError{Path: "a", Reason: "b"}, CodeReadError},
		{"предусловие гейта", gate.ErrNotPending, CodePreflight},
		{"ждёт решения", gate.PendingError{Change: "c", Step: "1"}, CodeGatePending},
		{"шаг не найден", gate.NotFoundError{Step: "2"}, CodeNotFound},
		{"неверное решение", gate.ErrBadDecision, CodeUsage},
		{"полные не настроены", stepwork.ErrFullMissing, CodePreflight},
		{"прервано", stepwork.Interrupted{Err: errors.New("стоп")}, CodeInterrupted},
		{"ошибка шага", stepwork.Failed{Err: errors.New("сбой")}, CodeRunFailed},
		{"полные не прошли", stepwork.FullFailed{State: "failed"}, CodeChecks},
		{"запись не сохранилась", stepwork.RecordWriteError{Err: errors.New("диск")}, CodeIOError},
		{"worktree разошёлся", vcs.DivergedError{Files: []string{"a.go"}}, CodePreflight},
		{"прочее", errors.New("неизвестно"), CodeIOError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, Code(tc.err))
		})
	}
}
