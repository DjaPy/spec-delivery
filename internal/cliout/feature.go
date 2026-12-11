package cliout

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/feature"
	"github.com/djapy/spec-delivery/internal/model"
)

type featureDoc struct {
	Schema   int           `json:"schema"`
	Root     string        `json:"root"`
	Features []featureView `json:"features"`
}

type featureView struct {
	feature.Grooming
	Name         string          `json:"name"`
	Context      string          `json:"context"`
	ContextPath  string          `json:"contextPath"`
	RegistryPath string          `json:"registryPath"`
	Rows         []featureRow    `json:"rows"`
	Issues       []feature.Issue `json:"issues"`
}

type featureRow struct {
	feature.Row
	feature.Grooming
}

func FeatureJSON(w io.Writer, root string, features []feature.Overview) error {
	doc := featureDoc{Schema: FeatureSchema, Root: root, Features: make([]featureView, 0, len(features))}
	for _, f := range features {
		rows := make([]featureRow, 0, len(f.Rows))
		for _, row := range f.Rows {
			rows = append(rows, featureRow{Row: row, Grooming: row.Groomed})
		}
		doc.Features = append(doc.Features, featureView{
			Name: f.Name, Context: f.Context, ContextPath: f.ContextPath, RegistryPath: f.RegistryPath,
			Grooming: f.Groomed, Rows: rows, Issues: f.Issues,
		})
	}
	return writeJSON(w, doc)
}

func FeatureStatus(w io.Writer, features []feature.Overview) error {
	var b strings.Builder
	if len(features) == 0 {
		b.WriteString("продуктовых задач нет\n")
	}
	for i, f := range features {
		if i > 0 {
			b.WriteByte('\n')
		}
		writeFeature(&b, f)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("записать обзор продуктовой задачи: %w", err)
	}
	return nil
}

func writeFeature(b *strings.Builder, f feature.Overview) {
	fmt.Fprintf(b, "%s — %s\n", OneLine(f.Name), groomingLabel(f.Groomed))
	fmt.Fprintf(b, "  постановка — %s\n  реестр — %s\n", OneLine(f.ContextPath), OneLine(f.RegistryPath))
	if context := strings.TrimSpace(f.Context); context != "" {
		for _, line := range strings.Split(context, "\n") {
			fmt.Fprintf(b, "    %s\n", OneLine(line))
		}
	}
	for _, row := range f.Rows {
		writeFeatureRow(b, row)
	}
	for _, issue := range f.Issues {
		location := OneLine(issue.Path)
		if issue.Line != 0 {
			location += fmt.Sprintf(":%d", issue.Line)
		}
		fmt.Fprintf(b, "  %s — %s\n", location, OneLine(issue.Message))
	}
}

var sourceLabels = map[feature.Source]string{
	"planned":   "запланировано",
	"active":    "активное изменение",
	"archived":  "в архиве",
	"ambiguous": "найдено несколько архивов",
}

func writeFeatureRow(b *strings.Builder, row feature.Row) {
	mark := " "
	if row.Done {
		mark = "x"
	}
	source := sourceLabels[row.Source]
	fmt.Fprintf(b, "  [%s] %s — %s (%s)\n", mark, OneLine(row.Change), OneLine(row.Intent), source)
	fmt.Fprintf(b, "      %s\n", groomingLabel(row.Groomed))
	if len(row.Dependencies) != 0 {
		dependencies := strings.Join(row.Dependencies, ", ")
		fmt.Fprintf(b, "      зависит от %s\n", OneLine(dependencies))
	}
	if row.SourcePath != "" {
		fmt.Fprintf(b, "      документы — %s\n", OneLine(row.SourcePath))
	}
	writeReport(b, row)
}

func writeReport(b *strings.Builder, row feature.Row) {
	file := OneLine(row.ReportPath)
	if row.Report != nil {
		fmt.Fprintf(b, "      принято шагов — %d (%s)\n", row.Report.Count, file)
		if last := row.Report.Last; last != nil {
			fmt.Fprintf(b, "      последний — %s, попытка %d, %s\n",
				OneLine(last.Step), last.Attempt, last.Time.Format(time.RFC3339))
		}
		return
	}
	switch row.ReportState {
	case "missing":
		fmt.Fprintf(b, "      отчёт отсутствует (%s)\n", file)
	case "invalid", "unreadable":
		fmt.Fprintf(b, "      сведения о приёмке неизвестны (%s)\n", file)
	}
}

func groomingLabel(g feature.Grooming) string {
	reason := OneLine(g.Reason)
	switch g.Value {
	case model.ReadyYes:
		return "постановка проработана"
	case model.ReadyNo:
		return "нужна проработка — " + reason
	default:
		return "проработанность неизвестна — " + reason
	}
}
