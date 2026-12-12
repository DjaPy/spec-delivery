package cliout

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/gate"
)

type runChecks struct {
	Fast *gate.CheckRef `json:"fast"`
	Full *gate.CheckRef `json:"full"`
}

type runView struct {
	ID       string        `json:"id"`
	Change   string        `json:"change"`
	Step     nullable      `json:"step"`
	Attempt  any           `json:"attempt"`
	Agent    string        `json:"agent"`
	Model    nullable      `json:"model"`
	Phase    gate.Phase    `json:"phase"`
	State    gate.RunState `json:"state"`
	Started  time.Time     `json:"started"`
	Finished any           `json:"finished"`
	Pre      nullable      `json:"pre"`
	Post     nullable      `json:"post"`
	Fixes    int           `json:"fixes"`
	Tail     nullable      `json:"tail"`
	Pending  bool          `json:"gatePending"`
	Checks   runChecks     `json:"checks"`
	Reason   nullable      `json:"reason"`
}

func RunJSON(out io.Writer, root string, r gate.RunRecord) error {
	view := runView{
		ID: r.ID, Change: r.Change, Step: nullable(r.Step), Agent: r.Agent,
		Model: nullable(r.Model), Phase: r.Phase, State: r.State, Started: r.Started.UTC(),
		Pre: nullable(r.Pre), Post: nullable(r.Post), Fixes: r.Fixes, Tail: nullable(r.Tail),
		Pending: r.Pending, Checks: runChecks{Fast: r.Fast, Full: r.Full}, Reason: nullable(r.Reason),
	}
	if r.Attempt > 0 {
		view.Attempt = r.Attempt
	}
	if !r.Finished.IsZero() {
		view.Finished = r.Finished.UTC()
	}
	doc := struct {
		Schema int     `json:"schema"`
		Root   string  `json:"root"`
		Run    runView `json:"run"`
	}{Schema: RunSchema, Root: root, Run: view}
	return writeJSON(out, doc)
}

var runStateText = map[gate.RunState]string{
	gate.RunRunning: "выполняется", gate.RunPending: "ждёт приёмки", gate.RunComplete: "завершено",
	gate.RunFailed: "ошибка", gate.RunInterrupted: "прервано",
}

var runPhaseText = map[gate.Phase]string{
	gate.PhaseStart: "начало", gate.PhaseAgent: "работа исполнителя", gate.PhaseFast: "быстрые проверки",
	gate.PhaseFix: "исправление", gate.PhaseFinish: "передача на приёмку",
	gate.PhaseFull: "полные проверки", gate.PhaseDone: "итог",
}

func Run(out io.Writer, state string, r gate.RunRecord) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Выполнение %s: %s (%s)\n", r.ID, runStateText[r.State], runPhaseText[r.Phase])
	fmt.Fprintf(&text, "Изменение %s, исполнитель %s\n", OneLine(r.Change), OneLine(r.Agent))
	if r.Step != "" {
		fmt.Fprintf(&text, "Шаг %s, попытка %d, исправлений %d\n", r.Step, r.Attempt, r.Fixes)
	}
	if r.Model != "" {
		fmt.Fprintf(&text, "Модель: %s\n", OneLine(r.Model))
	}
	fmt.Fprintf(&text, "Начало: %s\n", r.Started.UTC().Format(time.RFC3339))
	if !r.Finished.IsZero() {
		fmt.Fprintf(&text, "Окончание: %s\n", r.Finished.UTC().Format(time.RFC3339))
	}
	runDetails(&text, state, r)
	if _, err := io.WriteString(out, text.String()); err != nil {
		return fmt.Errorf("вывести запись выполнения: %w", err)
	}
	return nil
}

func runDetails(text *strings.Builder, state string, r gate.RunRecord) {
	if r.Pre != "" {
		fmt.Fprintf(text, "Исходный снимок: %s\n", r.Pre)
	}
	if r.Post != "" {
		fmt.Fprintf(text, "Итоговый снимок: %s\n", r.Post)
	}
	if r.Fast != nil {
		fmt.Fprintf(text, "Быстрые проверки: %s (%s)\n", r.Fast.State, r.Fast.Tree)
	}
	if r.Full != nil {
		fmt.Fprintf(text, "Полные проверки: %s (%s)\n", r.Full.State, r.Full.Tree)
	}
	if r.Review {
		review := filepath.Join(state, "runs", r.ID, "review.yaml")
		fmt.Fprintf(text, "Проверяющие: %s\n", OneLine(review))
	}
	if r.Pending && r.State != gate.RunPending {
		text.WriteString("Сохранена приёмка, требуется решение человека.\n")
	}
	if r.Reason != "" {
		fmt.Fprintf(text, "Причина: %s\n", OneLine(r.Reason))
	}
	if r.Tail != "" {
		text.WriteString("Конец вывода исполнителя:\n")
		for line := range strings.SplitSeq(r.Tail, "\n") {
			fmt.Fprintln(text, Printable(line))
		}
	}
}
