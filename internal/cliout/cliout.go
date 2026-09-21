package cliout

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/djapy/workflow-sdd/internal/model"
)

const Schema = 1

var (
	nameStyle     = lipgloss.NewStyle().Bold(true)
	labelStyle    = lipgloss.NewStyle().Faint(true)
	readyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	notReadyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	unknownStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))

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
	Version      string `json:"version"`
	StatusSchema int    `json:"statusSchema"`
}

func StatusJSON(w io.Writer, root string, changes []model.Change, details bool) error {
	doc := statusDoc{Schema: Schema, Root: root, Changes: make([]changeView, 0, len(changes))}
	for _, c := range changes {
		doc.Changes = append(doc.Changes, view(c, details))
	}
	return writeJSON(w, doc)
}

func VersionJSON(w io.Writer, version string) error {
	return writeJSON(w, versionDoc{Version: version, StatusSchema: Schema})
}

func writeJSON(w io.Writer, doc any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("записать json: %w", err)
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
		nameStyle.Render(c.Name) + "  " + readiness(c.Verdict),
		labelStyle.Render("  режим:          ") + mode(c.Mode),
		labelStyle.Render("  работа агента:  ") + counts(model.CountsFor(c.Sections, model.AgentKinds...)),
		labelStyle.Render("  работа человека:") + " " + counts(model.CountsFor(c.Sections, model.HumanKinds...)),
	}
	if details {
		for _, s := range c.Sections {
			lines = append(lines, "    "+
				heading(s.Heading)+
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
		text += ": " + v.Reason
	}
	if len(v.Sections) > 0 {
		text += " — " + strings.Join(v.Sections, ", ")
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
