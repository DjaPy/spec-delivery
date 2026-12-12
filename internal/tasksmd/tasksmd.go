package tasksmd

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/model"
)

var (
	checkboxRe      = regexp.MustCompile(`^[ \t]*([-*+])[ \t]+\[([^\]]*)\](?:[ \t]+(.*))?[ \t]*$`)
	looseCheckboxRe = regexp.MustCompile(`^[-*+][ \t]*\[[^\]]*\](?:[^(\[]|$)`)
)

const (
	boxOpen      = "["
	boxClose     = "]"
	clearedBox   = "[ ]"
	reviewRepeat = "re-run review on fixes"
)

// ClearMarks unchecks tasks so versions that differ only in checkbox marks
// compare equal. It recognizes checkboxes the same way Parse does, leaving
// marks in code blocks and comments alone because they are not tasks.
func ClearMarks(data []byte) []byte {
	cleared := ClearSectionMarks(data, "")
	return cleared
}

// ClearSectionMarks clears checkbox marks in the given step. An empty step ID
// clears marks throughout the document for snapshot verification.
func ClearSectionMarks(data []byte, step string) []byte {
	var (
		out     bytes.Buffer
		raw     = slices.Collect(bytes.Lines(data))
		current string
	)
	mdscan.Walk(data, func(line mdscan.Line) {
		text := raw[line.Num-1]
		if line.Heading != "" {
			kind, number := model.ClassifyHeading(line.Heading)
			current = model.StepID(kind, number)
		}
		if line.Fenced || line.Comment {
			out.Write(text)
			return
		}
		box, ok := ParseCheckbox(line.Text)
		if !ok {
			out.Write(text)
			return
		}
		if step != "" && (current != step || !editableMark(line, box)) {
			out.Write(text)
			return
		}
		marked := boxOpen + box.Box + boxClose
		cleared := bytes.Replace(text, []byte(marked), []byte(clearedBox), 1)
		out.Write(cleared)
	})
	return out.Bytes()
}

// editableMark limits edit verification to standard marks in the task document.
func editableMark(line mdscan.Line, box Checkbox) bool {
	if line.HTML || line.Table {
		return false
	}
	switch box.Box {
	case " ", "x", "X":
		return true
	default:
		return false
	}
}

type Task struct {
	Line int
	Checkbox
}

func SectionTasks(data []byte, step string) []Task {
	var tasks []Task
	var current string
	mdscan.Walk(data, func(line mdscan.Line) {
		if line.Heading != "" {
			kind, number := model.ClassifyHeading(line.Heading)
			current = model.StepID(kind, number)
		}
		if current == step && !line.Fenced && !line.Comment {
			if box, ok := ParseCheckbox(line.Text); ok && editableMark(line, box) {
				tasks = append(tasks, Task{Line: line.Num, Checkbox: box})
			}
		}
	})
	return tasks
}

func IsReviewRepeat(text string) bool {
	return strings.HasSuffix(strings.ToLower(text), reviewRepeat)
}

func RepeatTask(data []byte) (Task, bool) {
	tasks := SectionTasks(data, string(model.KindFixes))
	if len(tasks) == 0 {
		return Task{}, false
	}
	last := tasks[len(tasks)-1]
	return last, IsReviewRepeat(last.Text)
}

func MarkTasks(data []byte, tasks []Task, marked []int, done bool) []byte {
	lines := slices.Collect(bytes.Lines(data))
	target := clearedBox
	if done {
		target = "[x]"
	}
	for _, task := range tasks {
		if slices.Contains(marked, task.Line) {
			i := task.Line - 1
			before := boxOpen + task.Box + boxClose
			lines[i] = bytes.Replace(lines[i], []byte(before), []byte(target), 1)
		}
	}
	result := bytes.Join(lines, nil)
	return result
}

type Checkbox struct {
	Marker string
	Box    string
	Text   string
}

func (c Checkbox) Done() bool {
	box := strings.TrimSpace(c.Box)
	return box == "x" || box == "X"
}

// LooksLikeCheckbox detects a list marker followed by brackets at the start
// of a line or table cell, even if ParseCheckbox rejects it. It excludes links
// like `[text](url)` and `[text][label]` to avoid flagging ordinary list items.
func LooksLikeCheckbox(line string) bool {
	return looseCheckboxRe.MatchString(strings.TrimLeft(line, " \t|>"))
}

func ParseCheckbox(line string) (Checkbox, bool) {
	m := checkboxRe.FindStringSubmatch(line)
	if m == nil {
		return Checkbox{}, false
	}
	return Checkbox{Marker: m[1], Box: m[2], Text: strings.TrimSpace(m[3])}, true
}

func Parse(data []byte) ([]model.Section, mdscan.Unclosed) {
	var (
		sections []model.Section
		current  = model.Section{Heading: model.PreambleHeading, Kind: model.KindUnclassified}
		started  bool
	)

	unclosed := mdscan.Walk(data, func(line mdscan.Line) {
		if line.Fenced || line.Comment {
			return
		}

		if line.Heading != "" {
			if started || current.Total > 0 {
				sections = append(sections, current)
			}
			started = true
			kind, number := model.ClassifyHeading(line.Heading)
			current = model.Section{Heading: line.Heading, Kind: kind, Number: number, Line: line.Num}
			return
		}

		if box, ok := ParseCheckbox(line.Text); ok {
			current.Total++
			if box.Done() {
				current.Done++
			} else {
				current.Open++
			}
		}
	})

	if started || current.Total > 0 {
		sections = append(sections, current)
	}
	return sections, unclosed
}
