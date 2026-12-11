package gate

import (
	"strconv"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
)

type AcceptedReport struct {
	Count int            `json:"count"`
	Last  *AcceptedStep  `json:"last"`
	Steps []AcceptedStep `json:"-"`
}

type AcceptedStep struct {
	Step    string    `json:"step"`
	Attempt int       `json:"attempt"`
	Time    time.Time `json:"time"`
}

type ReportProblem struct {
	Line    int
	Message string
}

func ReadAcceptedReport(data []byte) (AcceptedReport, ReportProblem) {
	var summary AcceptedReport
	var entry acceptedEntry
	var problem ReportProblem

	mdscan.Walk(data, func(line mdscan.Line) {
		if problem.Line != 0 || line.Fenced || line.Comment || line.HTML {
			return
		}
		if line.Heading != "" {
			problem = entry.finish(&summary)
			entry = acceptedEntry{}
			if heading, ok := strings.CutSuffix(line.Heading, stateSeparator+string(StateAccepted)); ok {
				kind, number := model.ClassifyHeading(heading)
				step := model.StepID(kind, number)
				entry = acceptedEntry{line: line.Num, headingStep: step}
			}
			return
		}
		if entry.line != 0 {
			problem = entry.read(line)
		}
	})
	if problem.Line == 0 {
		problem = entry.finish(&summary)
	}
	if problem.Line != 0 {
		return AcceptedReport{}, problem
	}
	return summary, ReportProblem{}
}

type acceptedEntry struct {
	line        int
	headingStep string
	step        AcceptedStep
	snapshots   bool
	files       bool
}

func (e acceptedEntry) finish(summary *AcceptedReport) ReportProblem {
	if e.line == 0 {
		return ReportProblem{}
	}
	if e.step.Step == "" || e.step.Time.IsZero() || !e.snapshots || !e.files {
		return ReportProblem{e.line, "запись о принятии шага неполная"}
	}
	summary.Count++
	summary.Last = &e.step
	summary.Steps = append(summary.Steps, e.step)
	return ReportProblem{}
}

func (e *acceptedEntry) read(line mdscan.Line) ReportProblem {
	switch key, value, _ := strings.Cut(line.Text, ": "); key + ": " {
	case stepPrefix:
		step, valid := parseAcceptedStep(value)
		if !valid || step.Step != e.headingStep || e.step.Step != "" {
			return ReportProblem{
				line.Num,
				"шаг или номер попытки указан неверно, противоречит заголовку или повторяется",
			}
		}
		e.step.Step, e.step.Attempt = step.Step, step.Attempt
	case timePrefix:
		decided, err := time.Parse(time.RFC3339, value)
		if err != nil || decided.IsZero() || !e.step.Time.IsZero() {
			return ReportProblem{line.Num, "время приёмки указано неверно или повторяется"}
		}
		e.step.Time = decided
	case snapshotsPrefix:
		if !validReportSnapshots(value) || e.snapshots {
			return ReportProblem{line.Num, "снимки указаны неверно или повторяются"}
		}
		e.snapshots = true
	case filesPrefix:
		_, valid := reportNumber(value)
		if !valid || e.files {
			return ReportProblem{line.Num, "число изменённых файлов указано неверно или повторяется"}
		}
		e.files = true
	}
	return ReportProblem{}
}

func parseAcceptedStep(text string) (AcceptedStep, bool) {
	step, number, found := strings.Cut(text, attemptSeparator)
	step, quoted := strings.CutPrefix(step, "`")
	attempt, valid := reportNumber(number)
	if !found || !quoted || !model.ValidStep(step) || !valid || attempt == 0 {
		return AcceptedStep{}, false
	}
	return AcceptedStep{Step: step, Attempt: attempt}, true
}

func reportNumber(value string) (int, bool) {
	n, err := strconv.Atoi(value)
	return n, err == nil && n >= 0 && strconv.Itoa(n) == value
}

func validReportSnapshots(value string) bool {
	before, after, found := strings.Cut(value, snapshotSep)
	before, starts := strings.CutPrefix(before, "`")
	after, ends := strings.CutSuffix(after, "`")
	return found && starts && ends && validReportHash(before) && validReportHash(after)
}

func validReportHash(hash string) bool {
	if len(hash) != shortHash {
		return false
	}
	_, err := strconv.ParseUint(hash, 16, 64)
	return err == nil
}
