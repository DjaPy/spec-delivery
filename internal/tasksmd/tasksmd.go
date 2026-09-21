package tasksmd

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/djapy/workflow-sdd/internal/mdscan"
	"github.com/djapy/workflow-sdd/internal/model"
)

var checkboxRe = regexp.MustCompile(`^[ \t]*[-*+][ \t]+\[([^\]]*)\](?:[ \t].*)?$`)

func ParseFile(path string) ([]model.Section, error) {
	f, err := os.Open(path) //nolint:gosec // путь собран из корня и имени change'а, сверенного со списком каталогов
	if err != nil {
		return nil, fmt.Errorf("открыть %s: %w", path, err)
	}
	defer f.Close()
	return Parse(f)
}

func Parse(r io.Reader) ([]model.Section, error) {
	var (
		sections []model.Section
		current  = model.Section{Heading: model.PreambleHeading, Kind: model.KindUnclassified}
		started  bool
	)

	err := mdscan.Walk(r, func(line mdscan.Line) bool {
		if line.Heading != "" {
			if started || current.Total > 0 {
				sections = append(sections, current)
			}
			started = true
			kind, number := model.ClassifyHeading(line.Heading)
			current = model.Section{Heading: line.Heading, Kind: kind, Number: number, Line: line.Num}
			return true
		}

		if m := checkboxRe.FindStringSubmatch(line.Text); m != nil {
			current.Total++
			if box := strings.TrimSpace(m[1]); box == "x" || box == "X" {
				current.Done++
			} else {
				current.Open++
			}
		}
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("разбор tasks.md: %w", err)
	}

	if started || current.Total > 0 {
		sections = append(sections, current)
	}
	return sections, nil
}
