package review

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

type Record struct {
	ID       string     `yaml:"id"`
	Change   string     `yaml:"change"`
	Step     string     `yaml:"step"`
	Attempt  int        `yaml:"attempt"`
	Base     string     `yaml:"base"`
	Commit   string     `yaml:"commit"`
	Tree     string     `yaml:"tree"`
	Previous string     `yaml:"previous,omitempty"`
	Outcomes [3]Outcome `yaml:"outcomes"`
}

func (r Record) Complete() bool {
	for _, outcome := range r.Outcomes {
		if outcome.State != execgroup.Passed || outcome.Report == nil {
			return false
		}
	}
	return true
}

func (r Record) Covered() []int {
	var lines []int
	for _, outcome := range r.Outcomes {
		if outcome.Report != nil {
			lines = append(lines, outcome.Report.Covered...)
		}
	}
	return lines
}

func (r Record) Marker() string {
	return "<!-- sdd:review " + r.ID + " -->"
}

func (r Record) Markdown() string {
	var out strings.Builder
	fmt.Fprintf(&out, "\n\n%s\n## Проверка %s\n\nДерево: `%s`\n", r.Marker(), r.ID, r.Tree)
	if r.Previous != "" {
		fmt.Fprintf(&out, "\nПредыдущая проверка: `%s`\n", r.Previous)
	}
	for _, outcome := range r.Outcomes {
		report := outcome.Report
		if report == nil {
			continue
		}
		fmt.Fprintf(&out, "\n### %s (%s)\n\n%s\n", outcome.Direction, outcome.Agent, plain(report.Summary))
		if len(report.Findings) == 0 {
			out.WriteString("\nНаходок нет.\n")
		}
		for _, finding := range report.Findings {
			fmt.Fprintf(&out, "\n- %s", plain(finding.File))
			if finding.Line > 0 {
				fmt.Fprintf(&out, ":%d", finding.Line)
			}
			fmt.Fprintf(&out, " — %s. %s\n", plain(finding.Description), plain(finding.Basis))
		}
	}
	text := out.String()
	return text
}

var escapeMarkdown = strings.NewReplacer("\\", "\\\\", "`", "\\`",
	"*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "<", "&lt;", ">", "&gt;", "#", "\\#", "|", "\\|",
	"&", "&amp;", "-", "\\-", "!", "\\!")

func plain(text string) string {
	joined := strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control)
	}), " ")
	clean := escapeMarkdown.Replace(joined)
	return clean
}
