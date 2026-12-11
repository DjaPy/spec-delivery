// Package ops — общие операции чтения и исполнения, которые используют и CLI, и
// протокол serve. Пакет не зависит от cobra: вывод и ExitError остаются в cli,
// а JSON строится в cliout.
package ops

import (
	"errors"

	"github.com/djapy/spec-delivery/internal/chains"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/stepwork"
	"github.com/djapy/spec-delivery/internal/vcs"
)

// Коды выхода — общий контракт CLI и протокола. Значения совпадают с кодами
// цепочек в internal/chains (CodePending=16, CodeInterrupted=19).
const (
	CodeOK          = 0
	CodeUsage       = 1
	CodeNoRoot      = 10
	CodeLint        = 11
	CodeNotFound    = 12
	CodeReadError   = 13
	CodeIOError     = 14
	CodePreflight   = 15
	CodeGatePending = 16
	CodeChecks      = 17
	CodeRunFailed   = 18
	CodeInterrupted = 19
)

// ErrRead помечает ошибки чтения, у которых нет собственного типизированного
// вида (например, часть документов продуктовой задачи не прочиталась).
var ErrRead = errors.New("не удалось прочитать проект")

// Code переводит типизированную ошибку в код выхода CLI. Оба транспорта
// используют одну таблицу, чтобы sddCode протокола совпадал с кодом CLI.
func Code(err error) int {
	if err == nil {
		return CodeOK
	}
	if isType[rootSelectionError](err) {
		return CodeNoRoot
	}
	var exit chains.Exit
	if errors.As(err, &exit) {
		return exit.Code
	}
	if errors.Is(err, gate.ErrNotChainExecution) {
		return CodeNotFound
	}
	if code, ok := runCode(err); ok {
		return code
	}
	return stateCode(err)
}

// runCode распознаёт ошибки исполнения и общие ошибки операций.
func runCode(err error) (int, bool) {
	switch {
	case errors.Is(err, stepwork.ErrFullMissing):
		return CodePreflight, true
	case isType[stepwork.FullFailed](err):
		return CodeChecks, true
	case isType[stepwork.RecordWriteError](err):
		return CodeIOError, true
	case isType[stepwork.Interrupted](err):
		return CodeInterrupted, true
	case isType[stepwork.Failed](err):
		return CodeRunFailed, true
	case isType[NotFoundError](err):
		return CodeNotFound, true
	case isType[UsageError](err):
		return CodeUsage, true
	case errors.Is(err, ErrRead):
		return CodeReadError, true
	default:
		return 0, false
	}
}

// stateCode распознаёт ошибки гейта, vcs и чтения проекта.
func stateCode(err error) int {
	switch {
	case isType[gate.ArtifactError](err):
		return CodeLint
	case isType[gate.PendingError](err):
		return CodeGatePending
	case isType[gate.NotFoundError](err), isType[gate.NoAttemptsError](err), isType[gate.ExecutionNotFound](err):
		return CodeNotFound
	case isType[gate.UsageError](err):
		return CodeUsage
	case isType[gate.PreflightError](err), isType[gate.AgentUnavailable](err),
		isType[vcs.PreflightError](err), isType[vcs.DivergedError](err),
		isType[vcs.RulesChangedError](err), isType[vcs.BlockedError](err):
		return CodePreflight
	case isType[project.ReadError](err):
		return CodeReadError
	case errors.Is(err, project.ErrNoRoot):
		return CodeNoRoot
	default:
		return CodeIOError
	}
}

func isType[T error](err error) bool {
	_, ok := errors.AsType[T](err)
	return ok
}
