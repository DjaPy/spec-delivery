package tasksmd

import (
	"regexp"
	"strings"

	"github.com/djapy/workflow-sdd/internal/mdscan"
	"github.com/djapy/workflow-sdd/internal/model"
)

var (
	checkboxRe      = regexp.MustCompile(`^[ \t]*([-*+])[ \t]+\[([^\]]*)\](?:[ \t]+(.*))?[ \t]*$`)
	looseCheckboxRe = regexp.MustCompile(`^[-*+][ \t]*\[[^\]]*\](?:[^(\[]|$)`)
)

type Checkbox struct {
	Marker string
	Box    string
	Text   string
}

func (c Checkbox) Done() bool {
	box := strings.TrimSpace(c.Box)
	return box == "x" || box == "X"
}

// Похоже на задачу, но ParseCheckbox мог её и не разобрать: маркер списка у
// начала строки или ячейки таблицы, а дальше скобки. Ссылки `[текст](url)` и
// `[текст][метка]` сюда не попадают, иначе находкой стал бы каждый пункт со ссылкой.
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
