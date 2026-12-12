package cliout

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/colorprofile"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/gate"
)

const (
	jsonNull = "null"
	gitDiff  = "git diff"
	noHash   = "—"
	indent   = "  "
	nested   = indent + indent
	colSep   = indent
	dashSep  = " — "
	itemSep  = ", "
	arrow    = " → "
	wordSep  = " "
	colonSep = ": "
)

// nullable encodes an empty value as JSON null so clients can distinguish
// a missing snapshot from an empty string without using string pointers.
type nullable string

func (n nullable) MarshalJSON() ([]byte, error) {
	if n == "" {
		return []byte(jsonNull), nil
	}
	data, err := json.Marshal(string(n))
	if err != nil {
		return nil, fmt.Errorf(jsonErr, err)
	}
	return data, nil
}

type attemptRef int

func (n attemptRef) MarshalJSON() ([]byte, error) {
	if n == 0 {
		return []byte(jsonNull), nil
	}
	data, err := json.Marshal(int(n))
	if err != nil {
		return nil, fmt.Errorf(jsonErr, err)
	}
	return data, nil
}

type fileView struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type gateFindingView struct {
	Rule    string `json:"rule"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

type commentView struct {
	File string     `json:"file"`
	Line int        `json:"line"`
	Text string     `json:"text"`
	From attemptRef `json:"from"`
}

type gateView struct {
	Change   string            `json:"change"`
	Step     string            `json:"step"`
	Heading  string            `json:"heading"`
	Attempt  int               `json:"attempt"`
	State    gate.State        `json:"state"`
	Refine   nullable          `json:"refine"`
	Pre      nullable          `json:"pre"`
	Post     nullable          `json:"post"`
	Checks   *gateChecks       `json:"checks"`
	Reason   nullable          `json:"reason"`
	Files    []fileView        `json:"files"`
	Findings []gateFindingView `json:"findings"`
	Comments []commentView     `json:"comments"`
}

type gateChecks struct {
	Fast checks.State `json:"fast"`
	Full checks.State `json:"full"`
}

type gateDoc struct {
	Schema int        `json:"schema"`
	Root   string     `json:"root"`
	Gates  []gateView `json:"gates"`
}

func GateJSON(w io.Writer, root string, views []gate.View) error {
	doc := gateDoc{Schema: GateSchema, Root: root, Gates: make([]gateView, 0, len(views))}
	for _, v := range views {
		doc.Gates = append(doc.Gates, toGateView(v))
	}
	return writeJSON(w, doc)
}

func toGateView(v gate.View) gateView {
	a := v.Attempt
	gv := gateView{
		Change:   v.Gate.Change,
		Step:     v.Gate.Step,
		Heading:  v.Gate.Heading,
		Attempt:  a.Number,
		State:    a.State,
		Refine:   nullable(a.Refine),
		Pre:      nullable(a.Pre),
		Post:     nullable(a.Post),
		Reason:   nullable(a.Reason),
		Files:    make([]fileView, 0, len(v.Files)),
		Findings: make([]gateFindingView, 0, len(a.Findings)),
		Comments: make([]commentView, 0, len(v.Comments)),
	}
	if a.Post != "" {
		gv.Checks = &gateChecks{Fast: v.Checks.Fast, Full: v.Checks.Full}
	}
	for _, f := range v.Files {
		gv.Files = append(gv.Files, fileView{Path: f.Path, Status: f.Status})
	}
	for _, f := range a.Findings {
		gv.Findings = append(gv.Findings, gateFindingView{Rule: f.Rule, File: f.File, Line: f.Line, Message: f.Message})
	}
	for _, c := range v.Comments {
		gv.Comments = append(
			gv.Comments,
			commentView{File: c.File, Line: c.Line, Text: c.Text, From: attemptRef(c.From)},
		)
	}
	return gv
}

func StepStarted(out io.Writer, root string, v gate.View) error {
	lines := []string{
		title(v) + colSep + attemptLabel(v.Attempt),
		labelStyle.Render(indent+"worktree: ") + relative(root, v.Worktree),
	}
	if v.Attempt.Refine != "" {
		lines = append(lines, labelStyle.Render(indent+"вход refine: ")+refineLabel(v.Attempt))
	}
	lines = append(lines, commentLines(v.Comments)...)
	return writeLines(out, lines)
}

func StepFinished(out io.Writer, v gate.View) error {
	summary := fmt.Sprintf("%s%s%s, изменено файлов: %d", title(v), colSep, stateLabel(v.Attempt), len(v.Files))
	lines := make([]string, 0, 1+len(v.Attempt.Findings))
	lines = append(lines, summary)
	for _, f := range v.Attempt.Findings {
		lines = append(lines, indent+gateFinding(f))
	}
	return writeLines(out, lines)
}

func GateList(out io.Writer, views []gate.View) error {
	if len(views) == 0 {
		return writeLines(out, []string{"гейтов нет"})
	}
	lines := make([]string, 0, len(views))
	for _, v := range views {
		line := strings.Join([]string{
			nameStyle.Render(Printable(v.Gate.Change)),
			Printable(v.Gate.Step),
			stateLabel(v.Attempt),
			attemptLabel(v.Attempt),
			Printable(v.Gate.Heading),
		}, colSep)
		lines = append(lines, line)
	}
	return writeLines(out, lines)
}

func GateShow(out io.Writer, v gate.View) error {
	a := v.Attempt
	lines := []string{
		title(v) + dashSep + Printable(v.Gate.Heading),
		labelStyle.Render(indent+"состояние: ") + stateLabel(a) + itemSep + attemptLabel(a),
	}
	if a.Refine != "" {
		lines = append(lines, labelStyle.Render(indent+"вид правки: ")+refineLabel(a))
	}
	snapshots := labelStyle.Render(indent+"снапшоты: ") + abbrev(a.Pre) + arrow + abbrev(a.Post)
	lines = append(lines, snapshots)
	if a.Post != "" {
		lines = append(
			lines,
			fmt.Sprintf("  проверки: fast %s, full %s", checkLabel(v.Checks.Fast), checkLabel(v.Checks.Full)),
		)
	}
	if a.Reason != "" {
		lines = append(lines, "  причина: "+OneLine(a.Reason))
	}
	if len(v.Files) > 0 {
		lines = append(lines, labelStyle.Render(indent+"файлы:"))
		for _, f := range v.Files {
			lines = append(lines, nested+Printable(f.Status)+wordSep+Printable(f.Path))
		}
	}
	if len(a.Findings) > 0 {
		lines = append(lines, labelStyle.Render(indent+"находки:"))
		for _, f := range a.Findings {
			lines = append(lines, nested+gateFinding(f))
		}
	}
	lines = append(lines, commentLines(v.Comments)...)
	if a.Post != "" {
		diff := strings.Join([]string{gitDiff, a.Pre, a.Post}, wordSep)
		lines = append(lines, labelStyle.Render(indent+"diff: ")+Printable(diff))
	}
	return writeLines(out, lines)
}

func checkLabel(state checks.State) string {
	if state == checks.StateUnchecked {
		return "не проверено"
	}
	return string(state)
}

func Decided(out io.Writer, v gate.View) error {
	line := title(v) + colSep + stateLabel(v.Attempt)
	return writeLines(out, []string{line})
}

func Commented(out io.Writer, v gate.View) error {
	last := len(v.Comments) - 1
	text := v.Comments[last].String()
	line := title(v) + colSep + "комментарий: " + Printable(text)
	return writeLines(out, []string{line})
}

func title(v gate.View) string {
	name := nameStyle.Render(Printable(v.Gate.Change))
	step := Printable(v.Gate.Step)
	return name + " шаг " + step
}

func attemptLabel(a gate.Attempt) string {
	return fmt.Sprintf("попытка %d", a.Number)
}

func refineLabel(a gate.Attempt) string {
	kind := string(a.Refine)
	return Printable(kind)
}

func stateLabel(a gate.Attempt) string {
	style := notReadyStyle
	switch a.State {
	case gate.StateAccepted:
		style = readyStyle
	case gate.StateRolledBack, gate.StateRefined, gate.StateAborted:
		style = unknownStyle
	case gate.StateRunning, gate.StatePending:
	}
	state := Printable(string(a.State))
	return style.Render(state)
}

func gateFinding(f gate.Finding) string {
	at := Printable(gate.Place(f.File, f.Line))
	rule := notReadyStyle.Render(Printable(f.Rule))
	message := Printable(f.Message)
	line := at + colonSep + rule + dashSep + message
	return line
}

func commentLines(comments []gate.Comment) []string {
	if len(comments) == 0 {
		return nil
	}
	lines := []string{labelStyle.Render(indent + "комментарии:")}
	for _, c := range comments {
		text := c.String() + gate.CarriedNote(c)
		lines = append(lines, nested+Printable(text))
	}
	return lines
}

func abbrev(hash string) string {
	if hash == "" {
		return noHash
	}
	short := gate.ShortHash(hash)
	return Printable(short)
}

func relative(base, path string) string {
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return Printable(path)
	}
	return Printable(rel)
}

func writeLines(out io.Writer, lines []string) error {
	w := colorprofile.NewWriter(out, colorEnv())
	for _, line := range lines {
		if err := write(w, line); err != nil {
			return err
		}
	}
	return nil
}
