package cliout

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/djapy/spec-delivery/internal/lint"
	"github.com/djapy/spec-delivery/internal/model"
)

const (
	Schema        = 1
	LintSchema    = 1
	GateSchema    = 1
	CheckSchema   = 1
	RunSchema     = 1
	FeatureSchema = 1
	ChainSchema   = 1

	jsonErr = "записать json: %w"
)

var (
	nameStyle     = lipgloss.NewStyle().Bold(true)
	labelStyle    = lipgloss.NewStyle().Faint(true)
	readyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	notReadyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	unknownStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))

	kindCol = lipgloss.NewStyle().Width(13).Faint(true)
)

type changeView struct {
	Name     string          `json:"name"`
	Ready    model.Readiness `json:"ready"`
	Reason   string          `json:"readyReason,omitempty"`
	Sections []string        `json:"readySections,omitempty"`
	Mode     model.Mode      `json:"mode"`
	Agent    model.Counts    `json:"agent"`
	Human    model.Counts    `json:"human"`
	Details  []model.Section `json:"sections,omitempty"`
}

type statusDoc struct {
	Schema  int          `json:"schema"`
	Root    string       `json:"root"`
	Changes []changeView `json:"changes"`
}

type versionDoc struct {
	Version       string `json:"version"`
	StatusSchema  int    `json:"statusSchema"`
	LintSchema    int    `json:"lintSchema"`
	GateSchema    int    `json:"gateSchema"`
	CheckSchema   int    `json:"checkSchema"`
	RunSchema     int    `json:"runSchema"`
	FeatureSchema int    `json:"featureSchema"`
	ChainSchema   int    `json:"chainSchema"`
}

type findingView struct {
	Change  string `json:"change"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Level   string `json:"level"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

type lintDoc struct {
	Schema   int           `json:"schema"`
	Root     string        `json:"root"`
	Findings []findingView `json:"findings"`
}

func LintJSON(w io.Writer, root string, findings []lint.Finding) error {
	doc := lintDoc{Schema: LintSchema, Root: root, Findings: make([]findingView, 0, len(findings))}
	for _, f := range findings {
		doc.Findings = append(doc.Findings, findingView{
			Change:  f.Change,
			File:    f.File,
			Line:    f.Line,
			Level:   string(f.Level),
			Rule:    f.Rule,
			Message: f.Message,
		})
	}
	return writeJSON(w, doc)
}

func Lint(out io.Writer, findings []lint.Finding) error {
	w := colorprofile.NewWriter(out, colorEnv())

	if len(findings) == 0 {
		return write(w, "находок нет")
	}
	for _, f := range findings {
		if err := write(w, finding(f)); err != nil {
			return err
		}
	}
	return nil
}

// Строка находки читается и человеком, и разборщиком вывода: место, уровень,
// идентификатор правила, объяснение. Строка 0 — про файл целиком.
func finding(f lint.Finding) string {
	place := f.File
	if f.Line > 0 {
		place = fmt.Sprintf("%s:%d", f.File, f.Line)
	}

	style := notReadyStyle
	if f.Level == lint.LevelError {
		style = errorStyle
	}
	level := style.Render(string(f.Level) + wordSep + f.Rule)
	line := Printable(place) + colonSep + level + dashSep + Printable(f.Message)
	return line
}

// Имена и заголовки пришли из файлов проекта: управляющий символ в них сменил бы
// в терминале заголовок окна или цвет, а невидимый символ форматирования (bidi)
// показал бы имя файла не тем, что оно есть. В вывод они идут заменёнными.
func Printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return utf8.RuneError
		}
		return r
	}, text)
}

// Одна строка для терминала: переводы строк (из stderr git) — пробелом, прочее
// невидимое — как в Printable.
func OneLine(text string) string {
	flat := strings.Join(strings.Fields(text), wordSep)
	return Printable(flat)
}

func StatusJSON(w io.Writer, root string, changes []model.Change, details bool) error {
	doc := statusDoc{Schema: Schema, Root: root, Changes: make([]changeView, 0, len(changes))}
	for _, c := range changes {
		doc.Changes = append(doc.Changes, view(c, details))
	}
	return writeJSON(w, doc)
}

func VersionJSON(w io.Writer, version string) error {
	doc := versionDoc{
		Version:       version,
		StatusSchema:  Schema,
		LintSchema:    LintSchema,
		GateSchema:    GateSchema,
		CheckSchema:   CheckSchema,
		RunSchema:     RunSchema,
		FeatureSchema: FeatureSchema,
		ChainSchema:   ChainSchema,
	}
	return writeJSON(w, doc)
}

func writeJSON(w io.Writer, doc any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", indent)
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf(jsonErr, err)
	}
	return nil
}

func view(c model.Change, details bool) changeView {
	v := changeView{
		Name:     c.Name,
		Ready:    c.Verdict.Ready,
		Reason:   c.Verdict.Reason,
		Sections: c.Verdict.Sections,
		Mode:     c.Mode,
		Agent:    model.CountsFor(c.Sections, model.AgentKinds...),
		Human:    model.CountsFor(c.Sections, model.HumanKinds...),
	}
	if details {
		v.Details = c.Sections
	}
	return v
}

func colorEnv() []string {
	names := []string{"TERM", "COLORTERM", "NO_COLOR", "CLICOLOR", "CLICOLOR_FORCE", "FORCE_COLOR", "TERM_PROGRAM"}

	env := make([]string, 0, len(names))
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func Status(out io.Writer, changes []model.Change, details bool) error {
	w := colorprofile.NewWriter(out, colorEnv())

	if len(changes) == 0 {
		return write(w, "активных change'ей нет")
	}

	for i, c := range changes {
		if i > 0 {
			if err := write(w, ""); err != nil {
				return err
			}
		}
		if err := statusOne(w, c, details); err != nil {
			return err
		}
	}
	return nil
}

// Счётчики агента и человека печатаются раздельно: общий счётчик смешал бы
// работу, которая ждёт агента, с работой, которая ждёт человека.
func statusOne(w io.Writer, c model.Change, details bool) error {
	lines := []string{
		nameStyle.Render(Printable(c.Name)) + colSep + readiness(c.Verdict),
		labelStyle.Render(indent+"режим:          ") + mode(c.Mode),
		labelStyle.Render(indent+"работа агента:  ") + counts(model.CountsFor(c.Sections, model.AgentKinds...)),
		labelStyle.Render(
			indent+"работа человека:",
		) + wordSep + counts(
			model.CountsFor(c.Sections, model.HumanKinds...),
		),
	}
	if details {
		for _, s := range c.Sections {
			lines = append(lines, nested+
				heading(Printable(s.Heading))+
				kindCol.Render(string(s.Kind))+
				counts(model.Counts{Total: s.Total, Done: s.Done, Open: s.Open}))
		}
	}

	for _, line := range lines {
		if err := write(w, line); err != nil {
			return err
		}
	}
	return nil
}

// Заголовок обрезается, а не переносится: перенос уводит колонки kind и счётчиков
// на следующую строку и ломает таблицу. Длина считается в знаках, не в байтах.
func heading(text string) string {
	const width = 36

	runes := []rune(text)
	if len(runes) > width {
		return string(runes[:width-1]) + "… "
	}
	return text + strings.Repeat(" ", width-len(runes))
}

func write(w io.Writer, line string) error {
	if _, err := fmt.Fprintln(w, line); err != nil {
		return fmt.Errorf("вывод: %w", err)
	}
	return nil
}

func readiness(v model.Verdict) string {
	text, style := "невыводимо", unknownStyle
	switch v.Ready {
	case model.ReadyYes:
		text, style = "готов", readyStyle
	case model.ReadyNo:
		text, style = "не готов", notReadyStyle
	case model.ReadyUnknown:
	}

	if v.Reason != "" {
		text += colonSep + v.Reason
	}
	if len(v.Sections) > 0 {
		sections := strings.Join(v.Sections, itemSep)
		text += dashSep + Printable(sections)
	}
	return style.Render(text)
}

func mode(m model.Mode) string {
	if m.Value != "" {
		return m.Value
	}
	return unknownStyle.Render("неизвестен: " + m.Reason)
}

func counts(c model.Counts) string {
	switch {
	case c.Total == 0:
		return "нет задач"
	case c.Open == 0:
		return fmt.Sprintf("закрыта (%d)", c.Total)
	default:
		return fmt.Sprintf("открыто %d из %d", c.Open, c.Total)
	}
}
